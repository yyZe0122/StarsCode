import type { CoreId, PromptParams, Sequence, WorkflowId } from "./types";

interface WorkflowControlTarget {
  workspace: string;
  tree_id: CoreId;
  pending_id: CoreId;
  expected_state_seq: Sequence;
}

export type WorkflowRedirect =
  | { node_id: WorkflowId; edge_id?: never; review_seq?: never }
  | { edge_id: WorkflowId; review_seq: Sequence; node_id?: never };

export interface WorkflowLimitChanges {
  max_total_attempts?: number;
  max_retries?: Record<WorkflowId, number>;
  max_reworks?: Record<WorkflowId, number>;
}

export type WorkflowAmendment = WorkflowLimitChanges & (
  | { node_id: WorkflowId; model: string; input?: string }
  | { node_id: WorkflowId; input: string; model?: string }
  | { node_id?: never; input?: never; model?: never }
);

export type WorkflowDecision =
  | { action: "continue" | "terminate"; args: Record<string, never> }
  | { action: "redirect"; args: WorkflowRedirect }
  | { action: "amend"; args: WorkflowAmendment };

export type WorkflowDecideParams = WorkflowControlTarget & WorkflowDecision & PromptParams;

export interface WorkflowResolveRunParams extends WorkflowControlTarget {
  run_id: CoreId;
  state: "failed" | "cancelled";
  confirmed: true;
  terminate?: boolean;
}
