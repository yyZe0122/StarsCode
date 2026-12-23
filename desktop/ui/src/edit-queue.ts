import { t } from "./i18n";
import { workspaceKey } from "./workspace-key";
import type { ConfigCheck } from "./edit-receipt";
import type { GetCommandReceiptParams, Mode } from "./types";
import type { UpdateBlocker } from "./update-target";

export interface EditTarget {
  workspace: string;
  scope: string;
  kind: string;
  id: string;
  draftId?: string;
  resource?: string;
  persistent: boolean;
  location: string;
}

export interface EditContext {
  readonly base: string;
  readonly generation: number;
  current(): boolean;
  remember(params: GetCommandReceiptParams, proof?: string | ConfigCheck): void;
  advance(nextBase: string): void;
  applied(nextBase: string): void;
  fail(reason: string): void;
  unknown(reason: string): void;
}

type Job = (ctx: EditContext) => Promise<void>;
type Options = { reason?: string; missing?: boolean; immediate?: boolean; run?: Job; cancelled?: () => void };
type Draft<T> = {
  raw: T; base: string; generation: number; reason: string; missing: boolean;
  receipt?: GetCommandReceiptParams; receiptGeneration?: number; preview?: string; config?: ConfigCheck;
};
type Entry = {
  key: string; resource: string; location: string; persistent: boolean;
  discardHandler?: { locked(): boolean; discarded(): void };
  damaged?: boolean;
  draft?: Draft<unknown>; safe?: unknown; saved?: string; problem?: string;
  timer?: number; job?: Job; cancelled?: () => void; checking?: boolean; paused?: boolean;
};
export type Edit<T> = ReturnType<typeof openEdit<T>>;

const prefix = "starscode.edit.v1.";
const entries = new Map<string, Entry>();
const queue = new Set<Entry>();
const running = t("写入中…", "Writing…");
const check = t("结果待核实，请核对原请求。", "Outcome unknown. Check the original receipt.");
const changed = t("基准已变化，请核对草稿和当前内容。", "The baseline changed. Compare this draft with the current version.");
const restored = t("已恢复本机草稿。继续编辑后才会生效。", "Local draft restored. Edit to resume.");
const storageError = t("本机草稿未能核实，修改仅在本窗保留。", "Local draft could not be verified. Changes are kept in this window only.");
const pending = t("更改尚未生效", "Changes not applied yet");
let generation = 0;
let frozen = false;
let active: Entry | undefined;
let mode: Mode | undefined;
let scanFailed = false;

// Known credential syntax can appear inside otherwise permitted free text,
// including pasted JSON. Private fields never rely on this secondary check.
export function sensitiveText(text: string) {
  return /\b(?:bearer|basic)\s+\S+|(?:\b|_)(?:api[_-]?key|authorization|(?:access[_-]?|refresh[_-]?|id[_-]?)?token|password|(?:client[_-]?)?secret)(?:\\?["'])?\s*[:=]\s*\S+|\b(?:sk-|ghp_|github_pat_|xox[baprs]-)[\w-]{6,}|:\/\/[^/\s]+@|-----BEGIN .*PRIVATE KEY-----/i.test(text);
}

function keyOf(target: EditTarget) {
  const path = workspaceKey(target.workspace);
  return prefix + JSON.stringify([target.persistent, path, target.scope, target.kind, target.id, target.draftId ?? ""]);
}

function targetOf(key: string) {
  let parts: unknown;
  try { parts = JSON.parse(key.slice(prefix.length)); }
  catch { return; }
  if (!Array.isArray(parts) || parts.length !== 6 || typeof parts[0] !== "boolean"
    || !parts.slice(1).every(value => typeof value === "string")) return;
  const [persistent, workspace, scope, kind, id, draftId] = parts as [boolean, string, string, string, string, string];
  return { persistent, workspace, scope, kind, id, draftId };
}

// A removed or revised catalog entry may still own a pending receipt.
// Enumerate only the address, without reading the draft or starting a write.
export function retainedTargets(kind: string, persistent: boolean) {
  const targets: { workspace: string; scope: string; id: string; draftId: string }[] = [];
  for (const entry of entries.values()) {
    if (!entry.draft || entry.damaged || entry.persistent !== persistent) continue;
    const target = targetOf(entry.key);
    if (target?.kind !== kind || target.persistent !== persistent) continue;
    const { workspace, scope, id, draftId } = target;
    targets.push({ workspace, scope, id, draftId });
  }
  return targets;
}

function restore(entry: Entry) {
  if (!entry.persistent || mode === "ephemeral") return;
  try {
    const raw = localStorage.getItem(entry.key);
    if (raw === null) return;
    entry.saved = raw;
    if (raw.length > 512 * 1024) throw new Error();
    const data = JSON.parse(raw);
    if (typeof data.base !== "string" || !Number.isSafeInteger(data.generation) || data.generation < 1 || typeof data.missing !== "boolean"
      || typeof data.resource !== "string" || !data.safe || typeof data.safe !== "object"
      || data.receipt && (typeof data.receipt.method !== "string" || !/^[a-f0-9]{32}$/.test(data.receipt.request_id)
        || !/^[a-f0-9]{32}$/.test(data.receipt.origin_instance) || !Number.isSafeInteger(data.receiptGeneration))) throw new Error();
    generation = Math.max(generation, data.generation);
    entry.resource = data.resource;
    entry.safe = data.safe;
    entry.draft = { raw: data.safe, base: data.base, generation: data.generation,
      missing: data.missing, reason: data.receipt ? check : restored,
      ...(data.receipt && { receipt: data.receipt, receiptGeneration: data.receiptGeneration, preview: data.preview, config: data.config }) };
  } catch {
    entry.damaged = entry.saved !== undefined;
    entry.problem = entry.damaged ? t("本机草稿已损坏或超限，请核对后单独放弃。", "Local draft is damaged or too large. Review and discard it individually.") : storageError;
  }
}

// No form, callback or reason string is serializable here. The owner supplies
// an explicit projection. Never replace another window's newer local edit.
function persist(entry: Entry) {
  if (!entry.persistent || mode === "ephemeral" || entry.damaged) return;
  const draft = entry.draft;
  try {
    const previous = localStorage.getItem(entry.key);
    if (previous !== (entry.saved ?? null)) throw new Error();
    if (!draft || entry.safe === undefined && !draft.receipt) {
      if (previous !== null) {
        localStorage.removeItem(entry.key);
        if (localStorage.getItem(entry.key) !== null) throw new Error();
      }
      delete entry.saved;
    } else {
      const { base, generation, missing, receipt, receiptGeneration, preview } = draft;
      const data = JSON.stringify({ base, generation, missing, receipt, receiptGeneration, preview,
        resource: sensitiveText(entry.resource) ? entry.key : entry.resource, safe: entry.safe ?? {},
        ...(receipt && draft.config && !sensitiveText(JSON.stringify(draft.config)) && { config: draft.config }) });
      if (data.length > 512 * 1024) throw new Error();
      if (data !== previous) localStorage.setItem(entry.key, data);
      entry.saved = data;
      if (localStorage.getItem(entry.key) !== data) throw new Error();
    }
    delete entry.problem;
  } catch {
    entry.problem = storageError;
  }
}

function cancel(entry: Entry, dispatching = false) {
  const cancelled = entry.cancelled;
  if (entry.timer !== undefined) window.clearTimeout(entry.timer);
  delete entry.timer;
  delete entry.job;
  delete entry.cancelled;
  delete entry.checking;
  queue.delete(entry);
  if (!dispatching) cancelled?.();
}

function pause(entry: Entry, reason: string) {
  cancel(entry);
  entry.paused = true;
  if (!entry.draft) return;
  if (!entry.draft.receipt) entry.draft.reason = reason;
  generation++;
  persist(entry);
}

// Register on handshake so hidden and not-yet-mounted drafts also participate
// in update checks. A reconnect never enqueues a retained edit.
export function editConnection(next?: Mode) {
  mode = next;
  for (const entry of entries.values()) {
    if (entry.job || entry === active) pause(entry, t("连接已变化，请核实后继续编辑。", "Connection changed. Review the draft before editing."));
  }
  if (next === "persistent") scan();
}

function scan() {
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key?.startsWith(prefix)) continue;
      const known = entries.get(key);
      if (known?.draft || known?.problem) continue;
      const entry: Entry = known ?? { key, resource: key, persistent: true, location: t("本机草稿", "Local draft") };
      const target = targetOf(key);
      if (target) {
        const { workspace, scope, kind, id, draftId } = target;
        entry.location = [workspace, scope, kind, id, draftId].filter(Boolean).join(" · ");
      }
      restore(entry);
      entries.set(key, entry);
      generation++;
    }
    scanFailed = false;
  } catch {
    scanFailed = true;
  }
}

function blocked(entry: Entry, except?: Entry) {
  return [...entries.values()].some(other => other !== except && other.resource === entry.resource && other.draft?.receipt);
}

function unresolvedEntry(resource: string) {
  return [...entries.values()].find(entry => entry.resource === resource && entry.draft?.receipt);
}

export function unresolvedEdit(resource: string) {
  return unresolvedEntry(resource)?.draft?.receipt?.request_id;
}

// Locate the editor that owns the lock without opening its draft or exposing its receipt.
export function unresolvedEditTarget(resource: string) {
  const entry = unresolvedEntry(resource);
  return entry && targetOf(entry.key);
}

async function drain() {
  if (active || frozen) return;
  for (const entry of queue) {
    const job = entry.job!;
    const verify = entry.checking;
    if (!verify && (entry.damaged || blocked(entry))) {
      pause(entry, check);
      continue;
    }
    cancel(entry, true);
    active = entry;
    entry.paused = false;
    const { generation: version, base } = entry.draft!;
    const dispatched = entry.draft!.receiptGeneration ?? version;
    let settled = false;
    const current = () => !frozen && !entry.paused && entry.draft?.generation === version && active === entry && !settled;
    const context: EditContext = {
      base, generation: version, current,
      remember(params, preview) {
        if (!current() || verify || entry.draft!.receipt) throw { code: "write_not_submitted" };
        const { origin_instance, request_id, method } = params;
        entry.draft!.receipt = { origin_instance, request_id, method };
        if (typeof preview === "object") entry.draft!.config = structuredClone(preview);
        else if (preview && /^[a-f0-9]{64}$/.test(preview)) entry.draft!.preview = preview;
        entry.draft!.receiptGeneration = version;
        generation++;
        persist(entry);
      },
      advance(nextBase) {
        if (!current()) throw { code: "write_not_submitted" };
        entry.draft!.base = nextBase;
        delete entry.draft!.receipt;
        delete entry.draft!.receiptGeneration;
        delete entry.draft!.config;
        generation++;
        persist(entry);
      },
      applied(nextBase) {
        if (settled) return;
        settled = true;
        const draft = entry.draft!;
        delete draft.receipt;
        delete draft.receiptGeneration;
        delete draft.config;
        if (draft.generation === dispatched) {
          delete entry.draft;
          delete entry.safe;
        } else if (draft.base === base) {
          // Only this object's verified predecessor can move its baseline.
          draft.base = nextBase;
          if (verify) draft.reason = restored;
        }
        generation++;
        persist(entry);
      },
      fail(reason) {
        if (settled) return;
        settled = true;
        delete entry.draft!.receipt;
        delete entry.draft!.receiptGeneration;
        delete entry.draft!.config;
        if (entry.draft!.generation === version) pause(entry, reason);
        else persist(entry);
      },
      unknown(reason) {
        if (settled) return;
        settled = true;
        entry.draft!.reason = reason;
        pause(entry, reason);
      },
    };
    try {
      entry.draft!.reason = running;
      await job(context);
    } catch {
      // Do not put exceptions or peer-controlled diagnostics into draft storage.
    } finally {
      if (!settled) {
        if (entry.draft?.receipt) context.unknown(check);
        else context.fail(pending);
      }
      active = undefined;
    }
  }
}

export function openEdit<T>(target: EditTarget, base: string) {
  if (target.persistent && [target.workspace, target.scope, target.kind, target.id, target.draftId, target.resource, base].some(value => value && sensitiveText(value))) {
    target = { ...target, persistent: false };
  }
  const key = keyOf(target);
  let entry = entries.get(key);
  if (!entry) {
    const resource = target.resource ?? (target.scope === "global" ? JSON.stringify([target.kind, target.id]) : key);
    entry = { key, resource, location: target.location, persistent: target.persistent };
    restore(entry);
    entries.set(key, entry);
  }
  const item = entry;
  item.location = target.location;
  function flush() {
    if (frozen || !item.job) return;
    if (item.timer !== undefined) window.clearTimeout(item.timer);
    delete item.timer;
    queue.add(item);
    void drain();
  }
  function read(): Draft<T> | undefined {
    if (!item.draft) return;
    const value = structuredClone(item.draft) as Draft<T>;
    if (item.problem) value.reason = item.problem + " " + value.reason;
    return value;
  }
  return {
    read, flush, workspace: target.workspace,
    // Only an external discard (Settings) must also clear the editor's live copy.
    setDiscardHandler(handler: NonNullable<Entry["discardHandler"]>) {
      item.discardHandler = handler;
    },
    setResource(resource: string): boolean {
      if (resource === item.resource) return true;
      if (!resource || frozen || item === active || item.draft?.receipt) return false;
      item.resource = resource;
      generation++;
      if (item.draft) persist(item);
      return true;
    },
    pending: () => item === active || !!item.job,
    problem: () => item.problem,
    blocked: () => !!item.damaged || blocked(item),
    change(raw: T, safe: Partial<T> | undefined, options: Options = {}) {
      if (frozen) {
        if (options.run) options.cancelled?.();
        return;
      }
      const prior = item.draft;
      cancel(item);
      const local = target.persistent && safe !== undefined;
      const missing = !!options.missing || !local;
      const reason = options.reason || (missing ? t("仅本窗保留", "Kept in this window") : t("本机草稿", "Local draft"));
      item.draft = { ...prior, raw: structuredClone(raw), base: prior?.base ?? base,
        generation: ++generation, reason, missing };
      item.safe = local ? structuredClone(safe) : undefined;
      persist(item);
      if (!options.run) return;
      if (options.cancelled) item.cancelled = options.cancelled;
      if (item.draft.base !== base && item !== active) return pause(item, changed);
      if (item.damaged || blocked(item, active)) return pause(item, check);
      const run = options.run;
      item.job = ctx => run({ ...ctx, applied(next) { ctx.applied(next); base = next; } });
      if (options.immediate) flush();
      else item.timer = window.setTimeout(flush, 450);
    },
    pause(reason: string) { pause(item, reason); },
    discard: () => discard(item),
    verify(run: Job) {
      if (frozen || item === active || !item.draft?.receipt) return;
      cancel(item);
      item.job = ctx => run({ ...ctx, applied(next) { ctx.applied(next); base = next; } });
      item.checking = true;
      flush();
    },
  };
}

export function editsIdle() {
  if (active || scanFailed || frozen) return false;
  for (const item of entries.values()) if (item.draft || item.problem) return false;
  return true;
}

export function checkpoint() {
  if (mode === "persistent") scan();
  const blockers: UpdateBlocker[] = [];
  if (scanFailed) blockers.push({ location: t("本机草稿", "Local drafts"), reason: storageError, target: { kind: "drafts" } });
  for (const item of entries.values()) {
    if (!item.draft && !item.problem && item !== active) continue;
    if (item.draft && item.persistent) persist(item);
    const reason = item.problem || (item === active ? running : item.draft?.reason || pending);
    blockers.push({ location: item.location, reason, target: { kind: "drafts", key: item.key } });
  }
  return { generation, blockers };
}

function discard(entry: Entry) {
  if (frozen || entry === active || entry.draft?.receipt || entry.persistent && mode === "ephemeral") return false;
  cancel(entry);
  if (entry.saved !== undefined) {
    try {
      if (localStorage.getItem(entry.key) !== entry.saved) throw new Error();
      localStorage.removeItem(entry.key);
      if (localStorage.getItem(entry.key) !== null) throw new Error();
    } catch {
      entry.problem = storageError;
      return false;
    }
  }
  delete entry.draft;
  delete entry.safe;
  delete entry.damaged;
  delete entry.problem;
  delete entry.saved;
  generation++;
  return true;
}

// Enumerate only descriptions. A removed workspace or deleted object no
// longer has an editor in which the user could discard its retained input.
export function retainedEdits() {
  if (mode === "persistent") scan();
  return [...entries.values()].filter(item => item.draft || item.problem).map(item => {
    const version = item.draft?.generation;
    const locked = item === active || !!item.draft?.receipt || !!item.discardHandler?.locked();
    const receipt = item.draft?.receipt, config = item.draft?.config;
    // A live mixed setup must also transfer the password to its original
    // credential editor. Only that editor can do that safely.
    const mixed = (item.draft?.raw as { password?: string })?.password;
    const verify = receipt && config && !mixed && item !== active
      ? (run: (ctx: EditContext, ticket: GetCommandReceiptParams, check: ConfigCheck) => Promise<void>) => {
        if (frozen || item === active || version !== item.draft?.generation || item.draft?.receipt !== receipt) return;
        cancel(item);
        item.job = ctx => run(ctx, receipt, config);
        item.checking = true;
        queue.add(item);
        void drain();
      } : undefined;
    return {
      key: item.key, location: item.location, reason: item.problem || item.draft?.reason || storageError,
      ticket: receipt?.request_id, locked, verify,
      discard() {
        if (locked || version !== item.draft?.generation || item.discardHandler?.locked() || !discard(item)) return false;
        item.discardHandler?.discarded();
        return true;
      },
    };
  });
}

export function freeze(expected: number) {
  if (frozen || checkpoint().blockers.length || generation !== expected) return false;
  frozen = true;
  return true;
}

export function resume() { frozen = false; }
export function isFrozen() { return frozen; }
