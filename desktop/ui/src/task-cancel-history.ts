import { task_history } from "./bridge";
import type { Sequence } from "./types";

interface Query {
  workspace: string;
  tree_id: string;
  task_id: string;
  run_id: string;
  head_seq: Sequence;
  admission_seq?: Sequence;
}

// Omit A to find the latest call, or pin it to check a prior receipt. Walk
// physical pages without moving the user's history window or stream cursor.
export async function readCall(query: Query, current: () => boolean) {
  const { run_id, ...params } = query;
  let cursor: Sequence | undefined;
  let admission = params.admission_seq;
  while (current()) {
    const page = await task_history({ params: cursor ? { ...params, before_seq: cursor } : params });
    if (!current() || page.tree_id !== params.tree_id || page.task_id !== params.task_id
      || page.head_seq !== params.head_seq || page.admission_seq !== params.admission_seq) return;

    // Even for child.admitted the outer admission identifies the page's task.
    // Never step past the newest invocation to a previous one in the same run.
    for (let i = page.records.length - 1; i >= 0; i--) {
      const row = page.records[i];
      admission ??= row.admission_seq;
      if (row.run_id !== run_id || row.admission_seq !== admission) return;
      if (row.type === "task_end" || (row.type === "task.state"
        && (row.state === "failed" || row.state === "cancelled"))) {
        return { admission, state: "ended" } as const;
      }
      if (row.type === "task.cancel_requested") return { admission, state: "requested" } as const;
      if (row.type === "task.admitted") {
        if (row.seq !== admission) return;
        return { admission, state: "open" } as const;
      }
    }
    const before = page.next_before_seq;
    if (!page.has_more || !before || (cursor && BigInt(before) >= BigInt(cursor))) return;
    cursor = before;
  }
}
