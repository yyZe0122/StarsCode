import { workspacePathKey, type ThreadSession } from "./session";
import type { Mode } from "./types";

const storageKey = "starscode.composer.drafts.v1";
const maxBytes = 64 * 1024;
const maxAge = 30 * 24 * 60 * 60 * 1000;
const encoder = new TextEncoder();
type Entry = { text: string; updatedAt: number };
export type DraftMode = Mode | "disconnected";

function key(workspace: string, tree: string) {
  return JSON.stringify([workspacePathKey(workspace), tree || "__new__"]);
}

function parse(raw: string): unknown {
  try { return JSON.parse(raw); }
  catch { return undefined; }
}

// The composer owns the in-memory drafts. Only ordinary text edits enter this queue.
export function createDraftStore(session: ThreadSession) {
  const pending = new Map<string, Entry>();
  const forgotten = new Set<string>();
  let timer: number;
  let generation = 0;

  function mode(): DraftMode {
    const { connection } = session;
    return connection.status === "connected" ? connection.negotiated.mode : "disconnected";
  }

  function sync(verify = false) {
    window.clearTimeout(timer);
    const current = mode();
    if (current === "ephemeral") {
      pending.clear();
      forgotten.clear();
    }
    // Only another persistent handshake can release queued edits after a disconnect.
    if (current !== "persistent") return;
    try {
      const raw = localStorage.getItem(storageKey);
      const data = parse(raw ?? "{}");
      if (!data || typeof data !== "object" || Array.isArray(data)) return;
      const entries = new Map<string, Entry>(Object.entries(data));
      for (const [id, entry] of pending) entries.set(id, entry);
      const cutoff = Date.now() - maxAge;
      const kept = new Map<string, Entry>();
      for (const [id, entry] of entries) {
        if (!entry || typeof entry.text !== "string" || !entry.text || !Number.isFinite(entry.updatedAt)
          || entry.updatedAt <= cutoff || entry.text.length > maxBytes || encoder.encode(entry.text).length > maxBytes) continue;
        const index = parse(id);
        if (!Array.isArray(index) || index.length !== 2) continue;
        const [workspace, tree] = index;
        if (typeof workspace !== "string" || !workspace || typeof tree !== "string" || !tree
          || forgotten.has(tree) && !pending.has(id)) continue;
        kept.set(id, { text: entry.text, updatedAt: entry.updatedAt });
      }
      const recent = [...kept].sort((a, b) => b[1].updatedAt - a[1].updatedAt).slice(0, 64);
      let expected = raw;
      const changing = pending.size || forgotten.size || recent.length !== entries.size;
      if (changing) {
        expected = recent.length ? JSON.stringify(Object.fromEntries(recent)) : null;
        if (expected !== raw) {
          if (expected === null) localStorage.removeItem(storageKey);
          else localStorage.setItem(storageKey, expected);
        }
      }
      // Verify the final collection, including removals, after applying the
      // size and age limits. Never acknowledge a write which silently failed.
      if ((changing || verify) && localStorage.getItem(storageKey) !== expected) return;
      pending.clear();
      forgotten.clear();
      return new Map(recent);
    } catch {
      // Storage may be disabled, full or malformed. Keep editing in this window.
    }
  }

  function flush() {
    if (pending.size || forgotten.size) sync();
  }
  window.addEventListener("pagehide", flush);
  window.addEventListener("beforeunload", flush);

  return {
    flush,
    get generation() { return generation; },
    checkpoint(drafts: { workspace: string; tree: string; text: string }[]) {
      if (!drafts.length && !pending.size && !forgotten.size) return [];
      const saved = sync(true);
      // Compare *all* owners against the same readback. Saving one at a time
      // would accept 65 drafts even though the last write evicted the first.
      if (!saved) return undefined;
      return drafts.filter(({ workspace, tree, text }) => saved.get(key(workspace, tree))?.text !== text);
    },
    read(workspace: string, tree: string) {
      return sync()?.get(key(workspace, tree))?.text ?? "";
    },
    save(owner: DraftMode, workspace: string, tree: string, text: string, immediate = false) {
      if (owner !== "persistent" || mode() === "ephemeral") return;
      generation++;
      const id = key(workspace, tree);
      pending.set(id, { text, updatedAt: Date.now() });
      window.clearTimeout(timer);
      if (!text || immediate) flush();
      else timer = window.setTimeout(flush, 250);
    },
    forgetTree(tree: string) {
      generation++;
      for (const id of pending.keys()) if (JSON.parse(id)[1] === tree) pending.delete(id);
      forgotten.add(tree);
      flush();
    },
  };
}
