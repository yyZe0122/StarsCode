import { supportsSteering } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { history_input_read } from "./bridge";
import type { RunStart } from "./history";
import { markGuidance, recordedSteer, steerText } from "./steer-card";

import type { ConnectionState, HistoryInputReadParams, RootHistoryRecord, RootViewParams, Sequence } from "./types";

const encoder = new TextEncoder();
const inlineLimit = 8 << 10;
const chunkLimit = 64 << 10;
const inputLimit = 1 << 20;

// Never publish a prefix. Every chunk must advance by its UTF-8 length and
// only the chunk ending at the archived byte count may report EOF.
export async function readText(target: Omit<HistoryInputReadParams, "offset">, bytes: number, current: () => boolean) {
  const parts: string[] = [];
  let offset = 0;
  while (current()) {
    const { text, next_offset, eof } = await history_input_read({ params: { ...target, offset } });
    if (!current()) return;
    const size = encoder.encode(text).byteLength;
    if (!size || size > chunkLimit || next_offset !== offset + size || next_offset > bytes
      || eof !== (next_offset === bytes)) throw new Error(t("输入分片与归档长度不符。", "Input chunk does not match the archived length."));
    parts.push(text);
    if (eof) return parts.join("");
    offset = next_offset;
  }
}

function message(text: string, note = false) {
  const row = document.createElement("p");
  row.className = note ? "output-user output-input-note" : "output-user";
  row.setAttribute("aria-label", t("用户输入", "User input"));
  row.textContent = text;
  return row;
}

// One subscription and fixed browsing head. Only retain disclosures that
// are still mounted after a page change or a live-tail trim.
export class InputMessages {
  readonly failed = new WeakSet<RunStart>();
  private readonly disclosures = new Map<RunStart, HTMLDetailsElement>();

  constructor(
    readonly connection: ConnectionState,
    private readonly base: RootViewParams & { head_seq: Sequence },
    private readonly resize: (change: () => void) => void,
  ) {}

  missing = (row: RootHistoryRecord): row is RunStart =>
    row.type === "run.started" && !row.input && !this.failed.has(row);

  prune() {
    for (const [row, fold] of this.disclosures) {
      if (!fold.isConnected) this.disclosures.delete(row);
    }
  }

  render(row: RunStart | Extract<RootHistoryRecord, { type: "steer.applied" }>) {
    if (row.type === "steer.applied") {
      return markGuidance(message(steerText(row.input), !recordedSteer(row.input)), row.seq, false);
    }
    const content = this.content(row);
    return row.steered && this.connection.status === "connected" && supportsSteering(this.connection.negotiated)
      ? markGuidance(content, row.seq, true) : content;
  }

  private content(row: RunStart) {
    const { input, run_id, seq } = row;
    if (!input) return message(this.failed.has(row) ? t("用户输入读取失败", "Could not load user input") : t("正在读取用户输入…", "Loading user input…"), true);
    if (input.state !== "recorded") {
      return message(input.state === "withheld" ? t("用户输入受限", "User input restricted") : t("本轮未记录用户输入", "No user input recorded for this turn"), true);
    }
    const { bytes, text } = input;
    if (!Number.isInteger(bytes) || bytes < 1 || bytes > inputLimit
      || (bytes <= inlineLimit ? text === undefined || encoder.encode(text).byteLength !== bytes : text !== undefined)) {
      return message(t("用户输入校验失败", "Could not verify user input"), true);
    }
    if (text !== undefined) return message(text);
    const existing = this.disclosures.get(row);
    if (existing) return existing;

    const { workspace, tree_id, head_seq } = this.base;
    const target = {
      workspace, tree_id, run_id, task_id: tree_id, admission_seq: seq,
      head_seq: BigInt(seq) > BigInt(head_seq) ? seq : head_seq,
    };
    const fold = document.createElement("details");
    fold.className = "output-user";
    const summary = document.createElement("summary");
    const size = bytes.toLocaleString(locale);
    summary.textContent = t(`用户输入 · ${size} 字节`, `User input · ${size} bytes`);
    const body = document.createElement("p");
    fold.append(summary, body);
    this.disclosures.set(row, fold);
    let request = 0;
    fold.ontoggle = async () => {
      const id = ++request;
      const current = () => request === id && fold.isConnected && fold.open;
      body.textContent = "";
      delete body.dataset.recorded;
      if (!current()) return;
      body.textContent = t("正在读取…", "Loading…");
      try {
        const full = await readText(target, bytes, current);
        if (full !== undefined && current()) this.resize(() => {
          body.textContent = full;
          body.dataset.recorded = "true";
        });
      } catch {
        if (current()) this.resize(() => { body.textContent = t("用户输入读取失败，请收起后重新展开。",
          "Could not load user input. Collapse and reopen to try again."); });
      }
    };
    return fold;
  }
}
