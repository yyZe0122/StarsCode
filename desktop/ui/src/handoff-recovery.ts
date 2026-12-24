import { overrides, type HandoffRequest } from "./turn";
import type { ProjectedRoot } from "./projection";
import type { HandoffConfirmation, HandoffContext, Negotiated, PreparedHandoff, RootView, StartTurnParams, TurnHandoff } from "./types";
import { sameSelection, supportsContinuity, supportsShared, withSkips } from "./shared-wire";

export type PreparedTransfer = { record: PreparedHandoff; context?: HandoffContext };

export function confirmation({ record, context }: PreparedTransfer, newThread = false): HandoffConfirmation {
  const { base_seq, body, confirmation_sha256, plan } = record;
  if ((plan?.action === "replace") !== newThread || !!plan?.import !== newThread || !!plan !== !!context) throw { code: "invalid_handoff" };
  return { confirmed: true, base_seq, body, confirmation_sha256, ...(plan && context && { context, action: plan.action }),
    ...(newThread && { confirm_new: true }) };
}

export function nextPreparation(request: HandoffRequest, { record, context }: PreparedTransfer, custom = false): HandoffRequest {
  const { plan, body, continuity, ...metadata } = record;
  if (!plan || !context) return { ...request, reviewed: metadata };
  const route = plan.import;
  return { input: request.input, prepare: request.prepare, context: withSkips(context, plan),
    ...(request.expected && { expected: request.expected }), ...(custom && { editedBody: body }),
    reviewed: { ...metadata, ...(route && { route: { mode: route.mode,
      ...(route.model && { model: route.model }), ...(route.reason && { reason: route.reason }) } }) } };
}

export function afterRefusal(code: string, root: RootView, params: StartTurnParams, request?: HandoffRequest,
  ack?: Negotiated, agent?: string): HandoffRequest | undefined {
  if (params.session_id !== root.tree_id || root.effort_locked === true) return;
  if (code === "handoff_context_overflow" && params.handoff && request?.context) return request;
  if (code === "handoff_resume_unverified" && params.handoff?.action === "resume" && request?.context) {
    return { ...request, context: { ...request.context, fresh: true }, expected: code };
  }
  const { driver, model } = root.selection;
  // A cold root can lack a profile. Only the negotiated refusal permits a read-only probe.
  const unavailable = code === "resume_unavailable" && driver === "acp" && (agent === "local-command" || agent === "acp")
    && ack?.mode === "persistent" && supportsContinuity(ack) && supportsShared(ack) && !!root.selection.backend_ref
    && !request && !params.profile_ref && (!params.mode || params.mode === root.selection.requested_mode)
    && (!params.permission_tier || params.permission_tier === root.selection.permission_tier);
  if ((unavailable || code === "context_withdrawn" || code === "handoff_history_unverified" && driver === "codex")
      && !params.handoff && !params.attachments
      && (!params.role || params.role === root.selection.role)
      && (!params.driver || params.driver === driver) && (!params.model || params.model === model)
      && (!params.provider || params.provider === root.selection.provider)) {
    return { input: params.input, expected: code, prepare: {
      workspace: params.workspace, tree_id: root.tree_id, driver, model, ...overrides(params),
      ...(params.permission_tier && { permission_tier: params.permission_tier }),
      ...(params.mode && { mode: params.mode }), ...(params.effort && { effort: params.effort }),
      ...(params.provider && { provider: params.provider }),
    } };
  }
}

export type Attempt = {
  request: HandoffRequest;
  run: string;
  hash: string;
  action: string;
};

export function matchesReceipt(root: ProjectedRoot, receipt: TurnHandoff, attempt?: Attempt, shared = true) {
  const prior = shared && root.handoffProduct;
  const result = receipt.import?.result;
  if (prior && !result) return false;
  if (prior && prior !== true && (prior.mode !== receipt.import?.mode || prior.model !== receipt.import?.model
    || prior.result?.sha256 !== result?.sha256 || prior.result?.bytes !== result?.bytes || prior.result?.mode !== result?.mode
    || prior.result?.attempted !== result?.attempted || prior.result?.reason !== result?.reason)) return false;
  if (receipt.state !== root.handoff_state || BigInt(receipt.base_seq) + 1n !== BigInt(root.start_seq)
    || receipt.reason === "handoff_not_sent" && root.state !== "failed"
    || root.effort_locked === true && !!receipt.import
    || root.handoffConfirmation && root.handoffConfirmation !== receipt.confirmation_sha256
    || root.handoffTarget && !sameSelection(root.handoffTarget, receipt.target)
    || root.handoffReason !== undefined && root.handoffReason !== (receipt.reason ?? "")
    || !sameSelection(receipt.effective_binding.selection, root.selection)
    || (receipt.state === "applied" ? BigInt(receipt.effective_binding.seq) <= BigInt(root.start_seq)
      || BigInt(receipt.effective_binding.seq) > BigInt(root.head_seq) || !sameSelection(receipt.target, root.selection)
      : receipt.source.seq !== receipt.effective_binding.seq || !sameSelection(receipt.source.selection, root.selection))) return false;
  return !attempt || attempt.run === root.run_id && attempt.request.prepare.tree_id === root.tree_id && matchesAttempt(receipt, attempt);
}

export function matchesAttempt(receipt: TurnHandoff, attempt: Omit<Attempt, "run">) {
  const { reviewed } = attempt.request;
  if (!reviewed) return false;
  const source = receipt.source.selection;
  if (source.driver === receipt.target.driver && source.model === receipt.target.model
    && source.backend_ref === receipt.target.backend_ref) return false;
  const result = receipt.import?.result;
  // Opening a target assigns its backend reference after confirmation.
  const target = { ...receipt.target };
  if (!reviewed.target.backend_ref) delete target.backend_ref;
  return attempt.hash === receipt.confirmation_sha256 && reviewed.confirmation_sha256 === receipt.confirmation_sha256
    && reviewed.base_seq === receipt.base_seq && reviewed.bytes === receipt.bytes && reviewed.sha256 === receipt.sha256
    && reviewed.source.seq === receipt.source.seq && sameSelection(reviewed.source.selection, receipt.source.selection)
    && sameSelection(reviewed.target, target)
    && (attempt.action === "replace") === !!receipt.import
    && (receipt.reason !== "handoff_resume_unverified" && receipt.reason !== "handoff_history_unverified" || attempt.action === "resume")
    && reviewed.route?.mode === receipt.import?.mode && reviewed.route?.model === receipt.import?.model
    && (reviewed.route?.mode !== "local" || !result || reviewed.route.reason === result.reason);
}

// Both automatic and manual reads retain only verified metadata for this turn.
export function observeReceipt(root: ProjectedRoot, receipt: TurnHandoff, expected?: string, attempt?: Attempt) {
  if (expected && expected !== receipt.confirmation_sha256 || !matchesReceipt(root, receipt, attempt)) return false;
  // A second lookup cannot turn a settled unknown outcome into permission to retry.
  if (receipt.state === "unconfirmed") {
    root.handoffConfirmation = receipt.confirmation_sha256;
    root.handoffReason = receipt.reason ?? "";
  }
  if (receipt.import?.result) {
    root.handoffConfirmation = receipt.confirmation_sha256;
    root.handoffProduct = receipt.import;
  }
  return true;
}

export function confirmedFailure(root: ProjectedRoot, receipt: TurnHandoff | null, attempt?: Attempt) {
  if (root.handoff_state !== "unconfirmed" || root.state !== "failed" && root.state !== "cancelled"
    || !receipt || !matchesReceipt(root, receipt, attempt)) return;
  if (receipt.reason === "handoff_not_sent" && !receipt.import && receipt.target.backend_ref
    && (attempt?.action === "open" || attempt?.action === "resume")) return receipt.reason;
  if (receipt.reason === "handoff_context_overflow") return receipt.reason;
  if (receipt.reason === "handoff_resume_unverified" && (!attempt || attempt.action === "resume")) return receipt.reason;
  // The target cannot receive an import before Core commits its final bytes.
  // This does not establish whether a compression request was already billed.
  if (attempt && receipt.import && !receipt.import.result && !receipt.reason) return "import_incomplete";
}
