import { editRefusal, get_command_receipt, profile_get, workflow_get } from "./bridge";
import { openEdit, sensitiveText, unresolvedEdit, type Edit, type EditContext } from "./edit-queue";
import { completedConflict } from "./edit-receipt";
import { t } from "./i18n";
import type { BridgeError, GetCommandReceiptParams, Negotiated, ProfileScope, ProfileWriteReceipt, WorkflowWriteReceipt } from "./types";
import { presetLockKey } from "./workflow-presets";

export type TemplateTarget = { workspace: string; scope: ProfileScope; kind: "workflow" | "profile"; id: string };
export const unknownWrite = t("结果待核实。请查询原请求回执，切勿重提。", "Outcome unknown. Check the original receipt. Do not resubmit.");
export const interrupted = t("本次未提交。请核对原目标和权限，继续编辑后重试。",
  "Not submitted. Check the original target and permissions before editing again.");
export const conflict = t("版本冲突。请对照当前文件和保留的草稿。", "Revision conflict. Compare the current file with the retained draft.");
export const applied = t("已生效", "Applied");
export const privateDraft = t("含敏感内容，仅本窗保留这些字段。", "Sensitive fields are kept in this window only.");

export function resourceKey({ workspace, scope, kind, id }: TemplateTarget) {
  return presetLockKey(workspace, scope, kind, id);
}

export function templateEdit<T>(target: TemplateTarget, ack: Negotiated, base: string, draftId = "") {
  const { workspace, scope, id, kind } = target;
  const title = kind === "profile" ? t("角色", "Role") : t("星链", "Chain");
  return openEdit<T>({ workspace, scope, kind, id, draftId, persistent: ack.mode === "persistent",
    location: [title, workspace, scope, id || draftId].filter(Boolean).join(" · "), resource: resourceKey(target) }, base);
}

// Apply only to an explicit projection. Keep non-sensitive siblings when a
// user pastes a credential into one title, prompt, ID or model reference.
export function safeFields<T>(projection: T) {
  let missing = false;
  const safe = JSON.parse(JSON.stringify(projection, (_key, value) => {
    if (typeof value !== "string" || !sensitiveText(value)) return value;
    missing = true;
    return "";
  })) as T;
  return { safe, missing };
}

export async function overrides({ workspace, kind, scope, id }: TemplateTarget) {
  const lower: ProfileScope[] = scope === "project" ? ["workspace", "global"] : scope === "workspace" ? ["global"] : [];
  const versions = await Promise.all(lower.map(async layer => {
    try {
      const file = kind === "profile"
        ? await profile_get({ params: { workspace, scope: layer, profile_id: id } })
        : await workflow_get({ params: { workspace, scope: layer, workflow_id: id } });
      const row = "profile" in file ? file.profile : file.workflow;
      if (file.scope !== layer || ("profile_id" in row ? row.profile_id : row.workflow_id) !== id
          || !/^[a-f0-9]{64}$/.test(file.revision)) throw { code: "invalid_result" };
      return row.state === "active" ? layer + " · " + file.revision : "";
    } catch (error) {
      if ((error as BridgeError).code === "not_found") return "";
      throw error;
    }
  }));
  return versions.filter(Boolean).join("\n");
}

export function pendingTemplate(target: TemplateTarget) {
  return !!unresolvedEdit(resourceKey(target));
}

export function refused(ticket: GetCommandReceiptParams | undefined, error: BridgeError) {
  return !ticket || error.code === "write_not_submitted" && !error.request_id
    || ticket.request_id === error.request_id && editRefusal(ticket.method, error.code);
}

// The caller awaits a single explicit action. If it expires while queued,
// return a definite pre-dispatch failure instead of leaving its UI locked.
export function dispatchEdit<T, R>(edit: Edit<T>, raw: T, run: (ctx: EditContext) => Promise<R>) {
  return new Promise<R>((resolve, reject) => {
    const { safe, missing } = safeFields(raw);
    edit.change(raw, safe, { immediate: true, missing, cancelled: () => reject({ code: "write_not_submitted" }),
      async run(ctx) {
        // Let the queue release its active entry before callers clean up a
        // definitively rejected command or schedule the following step.
        try {
          const value = await run(ctx);
          queueMicrotask(() => resolve(value));
        } catch (error) {
          queueMicrotask(() => reject(error));
        }
      } });
  });
}

type Receipt = ProfileWriteReceipt | WorkflowWriteReceipt;
function validReceipt({ scope, id, kind }: TemplateTarget, value: Receipt | undefined): value is Receipt {
  if (!value || value.scope !== scope || (kind === "profile" ? !("profile_id" in value) || value.profile_id !== id
    : !("workflow_id" in value) || value.workflow_id !== id)) return false;
  if (value.revision === "absent") return Object.keys(value).length === 3;
  return Object.keys(value).length === 4 && typeof value.revision === "string" && /^[a-f0-9]{64}$/.test(value.revision)
    && (value.state === "active" || value.state === "archived");
}

export async function originalReceipt(ticket: GetCommandReceiptParams, target: TemplateTarget, state: "active" | "archived" | "absent",
  operation: "save" | "delete" | "archive" = "save") {
  const { kind } = target;
  if (ticket.method !== kind + "_" + operation) return;
  try {
    const { command_receipt } = await get_command_receipt({ params: ticket });
    if (command_receipt.state !== "done" || !command_receipt.reply) return;
    const frame = JSON.parse(command_receipt.reply);
    if (frame.request_id !== ticket.request_id || Object.keys(frame).length !== 3) return;
    if (frame.kind === "error" && editRefusal(ticket.method, frame.code)) return { error: String(frame.code) };
    if (frame.kind !== "result" || !frame.value || Object.keys(frame.value).length !== 1) return;
    const receipt: Receipt | undefined = frame.value[kind + "_write"];
    if (!validReceipt(target, receipt) || (receipt.state ?? receipt.revision) !== state) return;
    return { receipt };
  } catch {
    // The original request remains locked, including across Core restarts.
  }
}

// A verified write followed by a different physical version is terminal.
// Stop any newer queued edit as well, without moving its base or clearing it.
export function pauseConflict(ctx: EditContext, edit: Pick<Edit<unknown>, "pause">) {
  ctx.fail(completedConflict);
  edit.pause(completedConflict);
}

export async function readBack(target: TemplateTarget, receipt: Receipt) {
  if (!validReceipt(target, receipt)) throw { code: "invalid_result" };
  const { workspace, scope, id, kind } = target;
  const layer = !workspace && scope === "global" ? { scope } as const : { workspace, scope };
  try {
    const file = kind === "profile" ? await profile_get({ params: { ...layer, profile_id: id } })
      : await workflow_get({ params: { ...layer, workflow_id: id } });
    const state = "profile" in file ? file.profile.state : file.workflow.state;
    if (file.scope !== scope || ("profile" in file ? file.profile.profile_id : file.workflow.workflow_id) !== id
        || typeof file.revision !== "string" || !/^[a-f0-9]{64}$/.test(file.revision)
        || state !== "active" && state !== "archived") throw { code: "invalid_result" };
    return file.revision === receipt.revision && state === receipt.state ? file : "conflict" as const;
  } catch (error) {
    if ((error as BridgeError).code !== "not_found") throw error;
    return receipt.revision === "absent" ? "absent" as const : "conflict" as const;
  }
}
