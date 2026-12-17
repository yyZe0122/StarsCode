import type { CoreId, Failure, OfficialDriver, RequestId, Sequence } from "./types";

export type LogLevel = "debug" | "info" | "warn" | "error";
export type LogComponent = "core" | "worktree" | "proctree" | "modelcatalog" | "injectscan" | "config" | "inspection";

export interface LogsFilter {
  level?: LogLevel;
  component?: LogComponent;
  tree_id?: CoreId;
}

export interface LogsSubscription {
  subscription_id: RequestId;
  head_seq: Sequence;
}

// Rust keeps the subscription's filter. Every page pins its own explicit H.
export type LogsQueryParams = { head_seq: Sequence; limit?: number } & (
  | { after_seq?: Sequence; before_seq?: never }
  | { before_seq?: Sequence; after_seq?: never }
);

export interface LogEntry {
  failure?: Failure;
  seq: Sequence;
  at: string;
  level: LogLevel;
  component: LogComponent;
  operation: string;
  result: string;
  duration_ms?: number;
  tree_id?: CoreId;
  run_id?: CoreId;
  task_id?: CoreId;
  // Anonymous within one Core instance only.
  provider_id?: CoreId;
  instance_id?: CoreId;
  attrs?: {
    count?: number;
    http_status?: number;
    driver?: "native" | OfficialDriver;
    reclaim_scope?: "tree" | "root_only" | "unconfirmed";
  };
}

export interface LogGapRange {
  code: "cursor_expired" | "slow_consumer";
  from_seq: Sequence;
  to_seq: Sequence;
}

export interface LogsPage {
  head_seq: Sequence;
  floor_seq: Sequence;
  entries: LogEntry[];
  has_more: boolean;
  next_after_seq?: Sequence;
  next_before_seq?: Sequence;
  gap?: LogGapRange & { code: "cursor_expired" };
  ingress_dropped: number;
}

export const logsErrorCodes = [
  "version_mismatch", "unsupported_command", "instance_changed", "protocol_error",
  "diagnostics_connection_required", "diagnostics_unavailable", "cursor_ahead",
  "request_id_conflict", "idempotency_full", "invalid_result", "receipt_too_large",
  "invalid_argument", "transport_error", "random_failed", "identity_mismatch",
  "not_running", "not_connected", "closed", "subscription_closed", "slow_consumer", "command_failed",
] as const;

export type LogsError = { code: typeof logsErrorCodes[number] };

export type LogsPush = { subscription_id: RequestId } & (
  | { kind: "log_entry"; entry: LogEntry }
  | ({ kind: "log_gap"; code: "slow_consumer" } & LogGapRange)
);

export type LogsFrame = LogsPush | { kind: "ended"; subscription_id: RequestId; error: LogsError | null };
