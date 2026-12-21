import { get_turn_handoff } from "./bridge";
import { importStatus } from "./handoff-import";
import { matchesReceipt } from "./handoff-recovery";
import { t } from "./i18n";
import type { ProjectedRoot } from "./projection";
import type { ThreadSession } from "./session";
import { element, handoffStatus, modelHint, verifyHandoff } from "./turn";
import type { HandoffAction, HandoffState, TurnHandoff, TurnUsagePage } from "./types";

type Entry = {
  start: string;
  state: HandoffState;
  hash: string | undefined;
  record?: TurnHandoff;
  row?: HTMLDetailsElement;
};

// root_turns does not identify handoffs. Mark only observed turns and
// explicit lookups in this conversation, without probing a page of runs.
export const handoffHistory = new WeakMap<ThreadSession, HandoffHistory>();

// Both views already show the delivery state. Explain only the next step.
export function receiptHint({ state, reason, import: route }: TurnHandoff) {
  if (reason === "handoff_history_unverified") return modelHint(reason);
  if (state !== "unconfirmed") return "";
  if (reason && reason !== "handoff_delivery_unconfirmed") return modelHint(reason);
  return route && !route.result && !reason ? "" : verifyHandoff;
}

export class HandoffHistory {
  private readonly entries = new Map<string, Entry>();
  private readonly submissions = new Map<string, { hash: string; action: HandoffAction }>();

  constructor(private readonly session: ThreadSession, private readonly changed: () => void) {
    handoffHistory.set(session, this);
  }

  clear() {
    this.entries.clear();
    this.submissions.clear();
  }

  submitted(run: string, hash: string, action: HandoffAction) {
    this.submissions.set(run, { hash, action });
    const entry = this.entries.get(run);
    if (entry?.record && entry.row) this.describe(run, entry.row, entry.record);
  }

  track(root: ProjectedRoot, event?: string) {
    const { run_id, start_seq, handoff_state, handoffConfirmation } = root;
    if (!handoff_state) return false;
    const prior = this.entries.get(run_id);
    if (prior?.state === handoff_state && event !== "handoff.compacted" && event !== "run.finished") return false;
    this.entries.set(run_id, { start: start_seq, state: handoff_state, hash: handoffConfirmation });
    return true;
  }

  usage({ run_id, start_seq, handoff_state }: TurnUsagePage) {
    if (!handoff_state || handoff_state === "pending" || this.entries.has(run_id) || run_id === this.session.root?.run_id) return;
    this.entries.set(run_id, { start: start_seq, state: handoff_state, hash: undefined });
    this.changed();
  }

  received(run: string, record: TurnHandoff) {
    const entry = this.entries.get(run);
    const start = String(BigInt(record.base_seq) + 1n);
    if (!entry) {
      this.entries.set(run, { start, state: record.state, hash: record.confirmation_sha256, record });
      this.changed();
    } else if (entry.start === start && entry.state === record.state && (!entry.hash || entry.hash === record.confirmation_sha256)) {
      entry.record = record;
      if (entry.row) this.describe(run, entry.row, record);
    }
  }

  private available() {
    return !this.session.workflowTree && !this.session.deleteBlocked && this.session.allows("get_turn_handoff");
  }

  row(run: string, start: string) {
    const entry = this.entries.get(run);
    if (!entry || entry.start !== start || !this.available()) return;
    if (entry.row) return entry.row;
    const row = entry.row = element("details", "", "turn-handoff");
    const summary = element("summary", handoffStatus[entry.state]);
    const body = element("div");
    body.setAttribute("role", "status");
    row.append(summary, body);
    if (entry.record) this.describe(run, row, entry.record);
    const session = this.session;
    const { connection, generation, selectedTree: tree_id, workspace } = session;
    const current = () => row.isConnected && row.open && this.entries.get(run) === entry
      && session.generation === generation && session.connection === connection && session.workspace === workspace
      && session.selectedTree === tree_id && session.root?.tree_id === tree_id && this.available();
    let loading = false;
    row.ontoggle = async () => {
      if (!current() || loading || entry.record || connection.status !== "connected") return;
      loading = true;
      body.textContent = t("正在核对交接记录…", "Checking the handoff record…");
      try {
        const record = await get_turn_handoff({ params: { tree_id, run_id: run }, ack: connection.negotiated, current });
        if (!current() || entry.record) return;
        if (!record || record.state !== entry.state || BigInt(record.base_seq) + 1n !== BigInt(start)
          || entry.hash && entry.hash !== record.confirmation_sha256
          || session.root?.run_id === run && !matchesReceipt(session.root, record)) throw { code: "invalid_result" };
        this.received(run, record);
      } catch {
        if (current() && !entry.record) body.textContent = t("暂时无法核实。收起后展开可重查，请勿重发。",
          "Could not verify the record. Collapse and reopen to check again. Do not resend.");
      } finally {
        loading = false;
      }
    };
    return row;
  }

  private describe(run: string, row: HTMLDetailsElement, record: TurnHandoff) {
    const { source, target, reason, state } = record;
    const submitted = this.submissions.get(run);
    const action = record.import ? "replace" : reason === "handoff_resume_unverified" || reason === "handoff_history_unverified" ? "resume"
      : submitted?.hash === record.confirmation_sha256 ? submitted.action : undefined;
    const mode = state !== "applied" ? "" : action === "resume" ? t("补充原线程", "Supplement original thread")
      : action ? t("新开后端线程", "New backend thread") : "";
    const route = element("p");
    route.append(element("bdi", source.selection.driver + " · " + source.selection.model), " → ",
      element("bdi", target.driver + " · " + target.model));
    row.querySelector("div")!.replaceChildren(route, ...[mode, importStatus(record), receiptHint(record)].filter(Boolean).map(text => element("p", text)));
  }
}
