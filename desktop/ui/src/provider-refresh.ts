import { config_get } from "./bridge";
import { clearInspections, inspectSaved, inspectionSequence, inspectionSnapshot, permittedInspection, recheckApprovals, retainInspectionDisplays,
  supportsInspection, type InspectionTarget, type Operation } from "./discovery-cache";
import { validBaseURL } from "./first-setup";
import { presetFor } from "./model-presets";
import { catalogSnapshot, connectCatalog, currentCatalog, observeCatalogRevision } from "./provider-catalog";
import type { ConfigOperation, Negotiated, ProviderView } from "./types";

export const intervals = [0, 5, 10, 15, 30, 60, 120];
const intervalKey = "starscode.providers.refreshMinutes";
const approvalPrefix = "starscode.providers.automatic.";
const localDenials = new Set<string>();
const observers = new Set<(key: string | null) => void>();
let minutes = 30;
let localInterval = false;

export function observeRefreshPreference(render: () => void, id?: string) {
  const key = id ? approvalPrefix + id : intervalKey;
  const update = (changed: string | null) => { if (changed === null || key === changed) render(); };
  observers.add(update);
  render();
  return () => observers.delete(update);
}

function save(key: string, data: string | null) {
  try {
    if (data === null) localStorage.removeItem(key);
    else localStorage.setItem(key, data);
    return localStorage.getItem(key) === data;
  } catch { return false; }
}

function storedMinutes() {
  try {
    const stored = localStorage.getItem(intervalKey);
    return stored === null ? 30 : intervals.find(value => String(value) === stored) ?? 0;
  } catch { return 0; }
}

export function refreshMinutes() {
  if (connected && currentCatalog(connected)) return minutes;
}

export function setRefreshMinutes(value: number) {
  if (refreshMinutes() === undefined || !intervals.includes(value)) return false;
  minutes = value;
  localInterval = !save(intervalKey, String(value));
  schedule();
  return !localInterval;
}

// Bind consent to the exact saved connection, including credential references.
// Never persist addresses, header names, credentials, account data or reports.
export async function customConnection(provider: ProviderView) {
  const options = provider.options;
  if (!options || presetFor(provider) || options.url_redacted || !validBaseURL(options.baseURL)) return;
  const headers = Object.entries(options.headers ?? {}).sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0);
  // Core deliberately hides literal values and file paths. Two different
  // references of that kind are indistinguishable, so keep them manual.
  const refs = [options.apiKey, ...headers.map(([, value]) => value)];
  if (refs.some(ref => ref.source !== "none" && (ref.source !== "env" || !ref.key))) return;
  const input = JSON.stringify([provider.id, provider.type, provider.protocol, options.baseURL,
    options.completionPath, options.anthropicVersion, options.responseFormat, options.apiKey.key,
    headers.map(([name, value]) => [name, value.key])]);
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(input));
  return Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, "0")).join("");
}

// Each fingerprint has its own slot. A new opaque marker on each opt-in
// prevents a quick revoke and re-enable from reviving an older request.
function grant(id: string) {
  if (!connected || !currentCatalog(connected) || localDenials.has(id)) return;
  try {
    const value = localStorage.getItem(approvalPrefix + id);
    if (value === null || /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(value)) return value;
  } catch { /* An unverifiable grant never authorizes a read. */ }
}

export function automaticPreference(id: string) {
  if (localDenials.has(id)) return "unsaved";
  const marker = grant(id);
  return marker === undefined ? "unavailable" : marker ? "on" : "off";
}

function approvalFor(id: string) {
  const marker = grant(id);
  if (marker) return { id, current: () => grant(id) === marker };
}

function approvalChanged(ack: Negotiated, key: string | null) {
  recheckApprovals(ack, key?.slice(approvalPrefix.length));
  for (const update of observers) update(key);
}

export function setAutoEnabled(ack: Negotiated, id: string, enabled: boolean) {
  if (!currentCatalog(ack)) return;
  const key = approvalPrefix + id;
  // Never fall back to a persisted grant after a failed revocation, even
  // when the same window reconnects or another preference changes.
  if (save(key, enabled ? crypto.randomUUID() : null)) localDenials.delete(id);
  else localDenials.add(id);
  approvalChanged(ack, key);
}

type Batch = { checked: number; failed: number };
type PendingBatch = { result: Promise<Batch>; generation?: number };
let connected: Negotiated | undefined;
let timer: number | undefined;
let batch: PendingBatch | undefined;
const operations: Operation[] = ["cli", "account", "models", "quota"];

function schedule() {
  window.clearInterval(timer);
  const ack = connected;
  if (ack && currentCatalog(ack)) {
    if (!localInterval) minutes = storedMinutes();
    if (minutes) timer = window.setInterval(() => {
      if (!localInterval && storedMinutes() !== minutes) return schedule();
      void refreshProviders(ack).catch(() => {});
    }, minutes * 60_000);
  }
  for (const update of observers) update(intervalKey);
}

window.addEventListener("storage", ({ key }) => {
  if (!connected || !currentCatalog(connected)) return;
  if (key === null || key === intervalKey) {
    localInterval = false;
    schedule();
  }
  if (key === null || key.startsWith(approvalPrefix)) approvalChanged(connected, key);
});

export function connectProviders(ack?: Negotiated) {
  if (ack === connected) return;
  const previous = connected;
  connected = ack;
  batch = undefined;
  connectCatalog(ack, () => {
    // The first local check may itself discover an external edit. Pin the
    // batch only once a complete saved snapshot has supplied its targets.
    if (batch?.generation !== undefined) batch = undefined;
    if (ack) clearInspections(ack);
  });
  if (previous) clearInspections(previous);
  schedule();
  if (ack && currentCatalog(ack)) void refreshProviders(ack).catch(() => {});
}

// Configuration writes refresh only local directories. A new connection or
// credential requires a scheduled or explicit lookup before contacting it.
export function settingsRevision(ack: Negotiated, revision?: string, before?: string, ops?: ConfigOperation[]) {
  const owner = currentCatalog(ack);
  if (!owner) return;
  const generation = owner.generation;
  if (ops && before && revision) retainInspectionDisplays(ack, before, revision, ops);
  observeCatalogRevision(ack, revision);
  if (generation === owner.generation) return;
  const current = () => currentCatalog(ack) === owner;
  for (const view of ["saved", "running"] as const) void catalogSnapshot(view, current, undefined, true, ack).catch(() => {});
}

async function declaration(target: InspectionTarget) {
  const { ack, id, driver, revision, main, basis } = target;
  const owner = currentCatalog(ack);
  if (!owner) throw { code: "cancelled" };
  const generation = owner.generation;
  const config = await config_get({ params: { provider_id: id } });
  if (owner !== currentCatalog(ack) || generation !== owner.generation) throw { code: "cancelled" };
  const { provider, saved_revision, runtime_revision } = config;
  observeCatalogRevision(ack, saved_revision, runtime_revision);
  if (config.state !== "editable" || !saved_revision || provider?.id !== id || revision && revision !== saved_revision
    || main !== undefined && config.main !== main || driver && (provider.driver ?? "native") !== driver
    || basis === "prospective" && runtime_revision !== null || basis === "running" && runtime_revision !== saved_revision) {
    throw { code: "config_conflict" };
  }
  return { ack, provider, main: config.main, saved_revision, runtime_revision, failure: config.failure };
}

export async function refreshInspection(target: InspectionTarget, operation: Operation) {
  const pending = inspectionSnapshot(target, operation)?.pending;
  if (pending) return pending;
  const since = inspectionSequence();
  const saved = await declaration(target);
  if (!supportsInspection(saved.provider, operation) || operation === "models" && saved.failure) {
    clearInspections(target.ack, target.id, operation);
    throw { code: saved.failure ? "credential_unavailable" : "forbidden", failure: saved.failure };
  }
  // A single explicit read is allowed without an opt-in. If there is a
  // grant, its revocation must also discard results from that period.
  const id = operation === "models" && saved.provider.options
    ? await customConnection(saved.provider).catch(() => undefined) : undefined;
  return inspectSaved(saved, operation, true, since, id ? approvalFor(id) : undefined);
}

export function refreshProviders(ack: Negotiated, manual = false) {
  const owner = currentCatalog(ack);
  if (!owner) return Promise.reject<Batch>({ code: "cancelled" });
  if (batch) return batch.result;
  const since = inspectionSequence();
  const current = () => currentCatalog(ack) === owner;
  const work = async () => {
    const result: Batch = { checked: 0, failed: 0 };
    const saved = catalogSnapshot("saved", current, undefined, true, ack, true);
    // A failure in the running view must not block authorized saved providers.
    const running = catalogSnapshot("running", current, undefined, true, ack, true).catch(() => undefined);
    const snapshot = await saved;
    if (!snapshot || !current() || batch !== pending || owner.revision !== snapshot.revision) throw { code: "config_conflict" };
    pending.generation = owner.generation;
    const { revision, page } = snapshot;
    const valid = () => current() && batch === pending && owner.generation === pending.generation;
    const providers = new Map(page.items.filter(item => item.enabled !== false).map(item => [item.provider_id, item.driver]));
    const queue = providers.entries();
    async function worker() {
      for (const [id, driver] of queue) {
        if (!valid()) return;
        const target = { ack, id, driver, revision, main: page.main };
        try {
          const saved = await declaration(target);
          const { provider } = saved;
          if (!valid()) return;
          if (provider.enabled === false || provider.options && (saved.failure || !supportsInspection(provider, "models"))) {
            clearInspections(ack, id);
            continue;
          }
          let approval: ReturnType<typeof approvalFor>;
          if (provider.options && !presetFor(provider)) {
            const fingerprint = await customConnection(provider);
            if (!fingerprint || !valid()) continue;
            approval = approvalFor(fingerprint);
            if (!approval) {
              recheckApprovals(ack, fingerprint);
              continue;
            }
          }
          const allowed = operations.filter(operation => permittedInspection(ack, operation, driver)
            && supportsInspection(provider, operation) && !(operation === "models" && saved.failure));
          await Promise.all(allowed.map(async operation => {
            await inspectSaved(saved, operation, manual, since, approval);
            if (!valid() || approval && !approval.current()) return;
            const state = inspectionSnapshot(target, operation)?.state;
            result.checked++;
            if (state?.status !== "ready" || state.report.failure) result.failed++;
          }));
        } catch {
          if (valid()) result.failed++;
        }
      }
    }
    await Promise.all(Array.from({ length: Math.min(4, providers.size) }, worker));
    if (!(await running)) result.failed++;
    if (!valid()) throw { code: "config_conflict" };
    return result;
  };
  const pending: PendingBatch = { result: work().finally(() => { if (batch === pending) batch = undefined; }) };
  batch = pending;
  return pending.result;
}
