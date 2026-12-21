import { root_turn_items } from "./bridge";
import { checkCandidatePages } from "./candidate-notice";
import { t } from "./i18n";
import { ToolCalls } from "./tool-call";
import type { ConversationTurn, RootTurnItemsParams, RootViewParams, Sequence, TurnItem } from "./types";

type Section = RootTurnItemsParams["section"];
type Snapshot = RootViewParams & { head_seq: Sequence };
const encoder = new TextEncoder();

function invalid(): never {
  throw new Error(t("轮次分片与请求不符。", "Turn fragments do not match the request."));
}

function bytes(item: TurnItem) {
  if (item.text !== undefined && typeof item.text !== "string" || typeof item.text_bytes !== "string"
    || !/^(0|[1-9]\d*)$/.test(item.text_bytes) || !Number.isSafeInteger(Number(item.text_bytes))) invalid();
  return encoder.encode(item.text ?? "").byteLength;
}

function checkOrder(items: TurnItem[], turn: ConversationTurn, section: Section, head: Sequence, includeInput: boolean) {
  let previous = BigInt(turn.start_seq) - 1n;
  const calls = new ToolCalls(BigInt(turn.start_seq));
  const end = BigInt(turn.end_seq ?? head);
  for (const [index, item] of items.entries()) {
    const process = item.type === "thinking" || item.type === "tool_start" || item.type === "tool_progress" || item.type === "tool_end";
    if (item.item_index !== String(index) || BigInt(item.first_seq) <= previous || BigInt(item.last_seq) < BigInt(item.first_seq)
      || BigInt(item.last_seq) > end || process !== (section === "process")
      || (item.type === "delta" || item.type === "thinking") && !item.text
      || !process && !["delta", "candidate", "model_fallback", "steer.applied"].includes(item.type)
      || item.type === "candidate" && !item.candidate?.steps.length
      || item.type === "model_fallback" && item.text !== "session" && item.text !== "local"
      || item.type === "steer.applied" && (!item.steer_id || (includeInput && item.input?.kind !== "user"))
      || item.input && (!includeInput || item.type !== "steer.applied" || item.input.kind !== "user")) invalid();
    calls.accept(item, item.first_seq, turn.run_id, turn.start_seq);
    previous = BigInt(item.last_seq);
  }
  if (section === "body") {
    checkCandidatePages(turn.start_seq, items.filter(item => item.type === "candidate")
      .map(item => ({ seq: item.first_seq, run: turn.run_id, notice: item.candidate })));
  } else {
    for (const issue of turn.process.issues) {
      const first = items[Number(issue.first_item_index)];
      if (first?.first_seq !== issue.first_seq || first.issues && !first.issues.includes(issue.kind)) invalid();
    }
  }
}

// Reply and notices share the body cursor. Never pass a prefix to Markdown.
export function inlineBody(turn: ConversationTurn, head: Sequence, includeInput: boolean) {
  if (turn.body_pending) {
    if (!turn.body_count) invalid();
    return;
  }
  const items = [...turn.reply, ...turn.notices].sort((a, b) => Number(a.item_index) - Number(b.item_index));
  if (items.length !== turn.body_count) invalid();
  if (items.some(item => item.offset !== "0" || String(bytes(item)) !== item.text_bytes)) return;
  checkOrder(items, turn, "body", head, includeInput);
  return items;
}

// Cursor offsets count UTF-8 bytes, not JavaScript code units. Keep all
// partial strings local to this read until the advertised item count and EOF
// agree. A jump to an issue loads its suffix first and then fills the prefix.
export async function readTurnItems({ workspace, tree_id, head_seq }: Snapshot, turn: ConversationTurn,
  section: Section, includeInput: boolean, current: () => boolean, target = "0") {
  const count = section === "body" ? turn.body_count : turn.process.item_count;
  const { run_id, start_seq } = turn;
  const first = Number(target);
  if (!Number.isSafeInteger(first) || first < 0 || first >= count) invalid();
  const items: TurnItem[] = [];
  async function range(index: number, until: number) {
    let offset = 0;
    let parts: string[] = [];
    while (current() && index < until) {
      const page = await root_turn_items({ params: {
        workspace, tree_id, head_seq, run_id, section, item_index: String(index), offset: String(offset),
        ...(section === "body" && includeInput && { include_input: true }),
      } });
      if (!current()) return;
      if (page.tree_id !== tree_id || page.head_seq !== head_seq || page.run_id !== run_id || page.start_seq !== start_seq
        || page.section !== section || !page.items.length) invalid();
      for (const item of page.items) {
        if (index === until && until < count) return;
        if (index >= count || item.item_index !== String(index) || item.offset !== String(offset)) invalid();
        if (!offset) items[index] = item;
        const start = items[index];
        if (start.first_seq !== item.first_seq || start.last_seq !== item.last_seq || start.text_bytes !== item.text_bytes
          || start.type !== item.type || start.at !== item.at || start.tool !== item.tool || start.tool_call_seq !== item.tool_call_seq
          || start.issues?.join() !== item.issues?.join()) invalid();
        const size = bytes(item);
        offset += size;
        if (!Number.isSafeInteger(offset) || offset > Number(item.text_bytes) || (!size && item.text_bytes !== "0")) invalid();
        if (size) parts.push(item.text!);
        if (String(offset) === item.text_bytes) {
          if (parts.length > 1) items[index] = { ...start, text: parts.join("") };
          parts = [];
          offset = 0;
          index++;
        }
      }
      if (page.eof !== (index === count) || (page.eof ? page.next !== undefined
        : page.next?.item_index !== String(index) || page.next.offset !== String(offset))) invalid();
    }
  }
  await range(first, count);
  if (first) await range(0, first);
  if (!current()) return;
  checkOrder(items, turn, section, head_seq, includeInput);
  return items;
}
