import { editRefusal, get_command_receipt } from "./bridge";
import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { element, uncertainWrites } from "./turn";
import type { BridgeError, RewindScope } from "./types";
import type { UpdateBlocker } from "./update-target";

type Target = { method: "root_worktree_create"; worktree_id: string; project_root: string }
  | { method: "root_worktree_clean"; worktree_id: string }
  | { method: "rewind_apply"; tree_id: string; run_id: string; head_seq: string; scope: RewindScope };
type Check = { session: ThreadSession; origin_instance: string; target: Target };

// Keep only the original address and the verification hint in this window.
// Two attempts at the same target must never release each other's lock.
const pending = new Set<UpdateBlocker>();
let generation = 0;

export function operationCheckpoint() {
  return { generation, blockers: [...pending] };
}

export function unconfirmedWrite(error: unknown) {
  const code = (error as BridgeError | null)?.code;
  // The bridge converts a lost exchange to run_unresolved. A transport
  // refusal before the frame was sent is not an unknown write.
  return !code || uncertainWrites.has(code) || code === "protocol_error";
}

async function readOriginal({ origin_instance, target }: Check, request_id: string) {
  const { method } = target;
  try {
    const { command_receipt } = await get_command_receipt({ params: { origin_instance, request_id, method } });
    if (command_receipt.state === "pending") return "pending";
    if (command_receipt.state !== "done" || !command_receipt.reply) return;
    const frame = JSON.parse(command_receipt.reply);
    if (frame.request_id !== request_id || Object.keys(frame).length !== 3) return;
    if (frame.kind === "error" && editRefusal(method, frame.code)) return "settled";
    if (frame.kind !== "result" || Object.keys(frame.value).length !== 1) return;
    // Rust checks the closed frame. Bind it to this method and selection.
    if (target.method === "rewind_apply") {
      const value = frame.value.checkpoint;
      if (value?.method === method && value.tree_id === target.tree_id && value.run_id === target.run_id
        && value.head_seq === target.head_seq && value.scope === target.scope
        && ["applied", "code_partial", "code_applied_only"].includes(value.status)) return "settled";
    } else {
      const value = frame.value[method];
      if (value?.worktree_id !== target.worktree_id) return;
      if (target.method === "root_worktree_clean") {
        if (value.worktree_state === "cleaned") return "settled";
      } else if (value.workspace !== target.project_root && value.branch
        && value.workspace.split(/[\\/]/).pop() === "root-" + target.worktree_id) return "settled";
    }
  } catch {
    // Missing or invalid evidence says nothing about the original operation.
  }
}

export function rememberOperation(location: string, reason: string, id?: string, check?: Check) {
  const request = id && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? id : "";
  const row = element("section", "", "operation-receipt");
  const item: UpdateBlocker = { location, reason, target: { kind: "receipts", row: () => row } };
  pending.add(item);
  const number = ++generation;
  const label = element("p", location + " · " + (request || "#" + number) + "\n" + reason);
  label.setAttribute("role", "alert");
  const unlock = element("button", t("已核实原请求，解除锁定", "I verified the original request · Unlock"), "quiet");
  function release() {
    if (!pending.delete(item)) return;
    if (row.contains(document.activeElement)) document.getElementById("activity-trigger")!.focus({ preventScroll: true });
    row.remove();
  }
  unlock.onclick = event => {
    if (event.isTrusted && event.detail <= 1 && !unlock.hidden) release();
  };
  row.append(label);
  if (request && check) {
    const { session } = check;
    const verify = element("button", t("核实原回执", "Check original receipt"));
    const status = element("p");
    status.setAttribute("role", "status");
    unlock.hidden = true;
    verify.onclick = async event => {
      if (!event.isTrusted || event.detail > 1 || verify.disabled || !pending.has(item)) return;
      const { connection, generation } = session;
      verify.disabled = unlock.hidden = true;
      const outcome = await readOriginal(check, request);
      verify.disabled = false;
      if (connection !== session.connection || generation !== session.generation || !pending.has(item)) return;
      if (outcome === "settled") return release();
      unlock.hidden = outcome === "pending";
      status.textContent = unlock.hidden ? t("仍在处理，请稍后再查。", "Still pending. Check again later.")
        : t("未取得确定回执，请先人工核实。", "No definite receipt. Verify the outcome manually first.");
    };
    row.append(verify, status);
  }
  row.append(unlock);
  document.getElementById("update-problem")!.after(row);
}
