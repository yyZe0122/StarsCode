import { config_get, editRefusal, get_command_receipt } from "./bridge";
import { t } from "./i18n";
import type { ConfigFile, ConfigOperation, ConfigSlot, ConfigWriteReceipt, GetCommandReceiptParams, ModelRuleReceipt } from "./types";

// Only stable, non-secret addressing and expected state. Never retain a
// credential name, command, header, argument list or the operation itself.
export type ConfigCheck = {
  file: ConfigFile | null;
  provider?: string;
  model?: string;
  absent?: boolean;
  enabled?: boolean;
  assignments?: Partial<Record<ConfigSlot, string>>;
  credential?: number;
  localSet?: boolean;
  role?: string;
  mcp?: true;
  server?: string;
};

export function configCheck(file: ConfigFile | null, ops: ConfigOperation[]): ConfigCheck {
  const target: ConfigCheck = { file };
  for (const op of ops) {
    if ("provider_id" in op) target.provider = op.provider_id;
    if ("model_key" in op && !target.model) target.model = op.model_key;
    if (op.op === "delete_model" || op.op === "delete_provider") target.absent = true;
    if (op.op === "put_provider" && op.fields.enabled !== undefined) target.enabled = op.fields.enabled;
    if (op.op === "set_binding") (target.assignments ??= {})[op.slot] = op.ref;
  }
  return target;
}

export const completedConflict = t("原请求已完成，当前版本与回执不同。已暂停写入，请对照后保留或放弃草稿。",
  "The original request completed, but the current revision differs. Writes are paused. Compare the versions, then keep or discard the draft.");

export async function readConfigReceipt(receipt: ConfigWriteReceipt, check: ConfigCheck) {
  const params = check.mcp ? { mcp: true as const } : check.role ? { roles: true as const }
    : check.provider ? { provider_id: check.provider, ...(check.model && { model_key: check.model }) } : {};
  const view = await config_get({ params }).catch(() => undefined);
  if (!view?.saved_revision || !receipt.saved_revision || check.provider && view.provider && view.provider.id !== check.provider) return;
  // A terminal result belongs to the original ticket even when a Core
  // restart or another writer makes its revision incomparable. It grants
  // no authority to adopt the new baseline or continue a credential write.
  if (view.saved_revision !== receipt.saved_revision) return "conflict" as const;
  if (view.state !== "editable" || check.file && view.active_file !== check.file) return;
  if (check.role && !view.roles?.includes(check.role)) return;
  if (check.mcp) {
    if (!view.mcp) return;
    const server = check.server && view.mcp.servers[check.server];
    if (check.server && (!!server === !!check.absent)) return;
    if (check.enabled !== undefined && (server || view.mcp).enabled !== check.enabled) return;
  } else if (check.provider) {
    if (check.absent && !check.model ? !!view.provider : view.provider?.id !== check.provider) return;
    if (check.model && !!view.model === !!check.absent) return;
    if (check.enabled !== undefined && view.provider?.enabled !== check.enabled) return;
    if (check.credential !== undefined) {
      const options = view.provider?.options;
      const ref = [options?.apiKey, ...Object.values(options?.headers ?? {})].filter(r => r?.source === "env")[check.credential];
      if (!ref || ref.local_set !== check.localSet) return;
    }
  }
  for (const [slot, value] of Object.entries(check.assignments ?? {})) {
    const actual = slot === "main" ? view.main : view.models?.[slot as Exclude<ConfigSlot, "main">];
    if ((actual ?? "") !== value) return;
  }
  return view;
}

const configMethods = ["config_apply", "config_init", "credential_set", "credential_delete"];

// A reread of the current value cannot establish delivery. Only inspect the
// original method's closed reply, and leave pending/unknown/absent locked.
export async function editReceipt(params: GetCommandReceiptParams) {
  try {
    const { command_receipt } = await get_command_receipt({ params });
    if (command_receipt.state !== "done" || !command_receipt.reply) return;
    const frame = JSON.parse(command_receipt.reply);
    if (frame.request_id !== params.request_id || Object.keys(frame).length !== 3) return;
    if (frame.kind === "error") {
      if (editRefusal(params.method, frame.code)) {
        return { error: String(frame.code) };
      }
      return;
    }
    const value = frame.value;
    if (frame.kind !== "result" || !value || typeof value !== "object" || Array.isArray(value)) return;
    if (params.method === "rename_root" && !Object.keys(value).length) return { renamed: true };
    if (Object.keys(value).length !== 1) return;
    const config = value.config_write;
    if (configMethods.includes(params.method) && config && Object.keys(config).length === 2
      && typeof config.saved_revision === "string" && /^[0-9a-f]{64}$/.test(config.saved_revision) && typeof config.restart_required === "boolean") {
      return { config: config as ConfigWriteReceipt };
    }
    const rule = value.model_rule_saved;
    if (params.method === "model_rule_save" && rule && Object.keys(rule).length === 2
      && typeof rule.revision === "string" && typeof rule.preview_revision === "string"
      && /^[0-9a-f]{64}$/.test(rule.revision) && /^[0-9a-f]{64}$/.test(rule.preview_revision)) {
      return { rule: rule as ModelRuleReceipt };
    }
  } catch {
    // No matching terminal receipt.
  }
}
