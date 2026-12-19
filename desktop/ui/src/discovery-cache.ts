import { supportsMethod } from "./protocol-helpers";
import { config_get, official_models_discover, provider_models_discover } from "./bridge";
import type {
  CredentialView, Negotiated, OfficialModelsDiscoverReport, OfficialModelsProduct, ProviderModelsDiscoverReport, ProviderView,
} from "./types";

export function localProduct(driver: string | undefined, mode?: string): OfficialModelsProduct | undefined {
  if (driver === "antigravity" && mode === undefined) return driver;
  if (mode === "local" && (driver === "codex" || driver === "claude" || driver === "antigravity")) return driver;
}

export function canDiscover(ack: Negotiated | undefined) {
  return supportsMethod(ack, "config_apply")
    && supportsMethod(ack, "official_models_discover");
}

// CredentialView masks ordinary header values too. Follow Core's header
// classification and exclude provider routing and client metadata.
const metadataHeaders = new Set([
  "lang", "language", "locale", "mode", "region", "debug", "log_level", "feature", "option",
  "accept", "accept-encoding", "accept-language", "content-language", "content-type", "user-agent",
  "anthropic-version", "title", "dnt", "sec-gpc", "save-data", "upgrade-insecure-requests",
  "openai-organization", "openai-project", "openai-beta", "anthropic-beta", "referer", "http-referer",
  "origin", "request-id", "trace-id", "traceparent", "tracestate",
]);

export function httpCredentialsReady(provider: ProviderView) {
  if (provider.enabled === false || !provider.options) return false;
  const { apiKey, headers = {} } = provider.options;
  const ready = (key: CredentialView) => key.source === "literal" || key.source === "file"
    || key.source === "env" && !!key.key && (key.local_set || key.process_override);
  if (!Object.values(headers).every(ready)) return false;
  if (apiKey.source !== "none") return ready(apiKey);
  return Object.keys(headers).some(name => {
    const key = name.toLowerCase().replace(/^x-/, "");
    return !key.startsWith("lc_") && !metadataHeaders.has(key);
  });
}

// Mirror Core's provider and setup/<product> locks. Reserve both in one step
// and wait for cancellation to settle before starting another inspection.
const slots = new Map<string, Promise<void>>();
const waiting: (() => void)[] = [];
let active = 0;

export function inspectionSlot<T>(provider: string, run: () => Promise<T>, product?: OfficialModelsProduct) {
  const keys = product ? ["setup/" + product, provider] : [provider];
  const result = Promise.all(keys.map(key => slots.get(key))).then(async () => {
    if (active < 4) active++;
    else await new Promise<void>(resolve => waiting.push(resolve));
    try { return await run(); }
    finally {
      const next = waiting.shift();
      if (next) next();
      else active--;
    }
  });
  const done = result.then(() => {}, () => {});
  for (const key of keys) slots.set(key, done);
  void done.then(() => {
    for (const key of keys) if (slots.get(key) === done) slots.delete(key);
  });
  return result;
}

export function officialSlot<T>(product: OfficialModelsProduct, run: () => Promise<T>, provider?: string) {
  return provider ? inspectionSlot(provider, run, product) : inspectionSlot("setup/" + product, run);
}

export interface SavedDiscoveryIdentity {
  ack: Negotiated;
  provider: ProviderView;
  saved_revision: string;
  // Omit for the saved catalog. A prospective running catalog explicitly passes null.
  runtime_revision?: string | null;
}

export interface SavedDiscoveryTarget extends SavedDiscoveryIdentity {
  current(): boolean;
  signal: AbortSignal;
}

export type DiscoveryReport = ProviderModelsDiscoverReport | OfficialModelsDiscoverReport;
type Completed = { status: "ready"; at: number; report: DiscoveryReport; runtime_revision: string | null }
  | { status: "failed"; at: number; error: unknown };
export type DiscoveryState = { status: "idle" | "pending" } | Completed;
type Entry = {
  state: DiscoveryState;
  controller: AbortController;
  consumers: Set<() => boolean>;
  result: Promise<Completed>;
};

// Each negotiation creates a new object, even when reconnecting to the same Core.
const connections = new WeakMap<Negotiated, Map<string, Entry>>();
export function inspectionLifetime(failed: boolean) {
  return failed ? 30_000 : 5 * 60_000;
}

function lookup({ ack, provider, saved_revision, runtime_revision }: SavedDiscoveryIdentity) {
  if (!supportsMethod(ack, "config_apply")
    || provider.enabled === false || !saved_revision) return;
  const product = localProduct(provider.driver, provider.auth_mode);
  if (provider.options ? !httpCredentialsReady(provider) || !supportsMethod(ack, "provider_models_discover")
    : !product || !canDiscover(ack)) return;
  const key = JSON.stringify([ack.instance_id, provider.id, saved_revision, product ?? "http"]);
  let entries = connections.get(ack);
  if (!entries) connections.set(ack, entries = new Map());
  for (const [id, entry] of entries) {
    const { state } = entry;
    if (!("at" in state)) continue;
    const failed = state.status === "failed" || !!state.report.failure || !["ok", "complete", "truncated"].includes(state.report.state);
    if (Date.now() - state.at >= inspectionLifetime(failed)) entries.delete(id);
  }
  const entry = entries.get(key);
  // Loading the first snapshot can change a prospective catalog to running
  // without changing the saved revision. Never pin a picker to the old basis.
  const stale = entry?.state.status === "ready" && runtime_revision !== undefined && entry.state.runtime_revision !== runtime_revision;
  return { entries, key, product, entry: stale ? undefined : entry };
}

export function discoveryState(target: SavedDiscoveryIdentity): DiscoveryState {
  return lookup(target)?.entry?.state ?? { status: "idle" };
}

export async function discoverSaved(target: SavedDiscoveryTarget, force = false): Promise<DiscoveryReport> {
  const { ack, provider, saved_revision, runtime_revision, signal, current } = target;
  const instance = ack.instance_id;
  const live = () => !signal.aborted && current() && ack.instance_id === instance;
  if (!live()) throw { code: "cancelled" };
  const found = lookup(target);
  if (!found) throw { code: "unsupported" };
  const { key, entries, product } = found;
  const { id: provider_id, driver } = provider;
  async function verify() {
    const saved = await config_get({ params: { provider_id } });
    if (saved.state !== "editable" || saved.saved_revision !== saved_revision || saved.provider?.id !== provider_id
      || saved.provider.enabled === false || saved.provider.driver !== driver) throw { code: "config_conflict" };
    if (saved.failure) throw { code: "credential_unavailable", failure: saved.failure };
    return saved.runtime_revision;
  }
  let entry = found.entry;
  // A mounted editor can outlive a change made by a different client. Recheck
  // the local declaration before reusing a report, without contacting the provider.
  if (!force && entry?.state.status === "ready") {
    const runtime = await verify();
    if (!live() || entries.get(key) !== entry) throw { code: "cancelled" };
    if (runtime_revision !== undefined && runtime_revision !== runtime) throw { code: "config_conflict" };
    return entry.state.report;
  }
  if (!entry || force && entry.state.status !== "pending") {
    const controller = new AbortController();
    const consumers = new Set<() => boolean>();
    const valid = () => !controller.signal.aborted && [...consumers].some(consumer => consumer());
    const call = { ack, current: valid, signal: controller.signal };
    const params = { provider_id, expected_revision: saved_revision };
    const result = inspectionSlot<DiscoveryReport>(provider_id, () => product
      ? official_models_discover({ ...call, params: { ...params, product, timeout_ms: 10000 } })
      : provider_models_discover({ ...call, params }), product)
      .then(async (report): Promise<Completed> => {
        if (!valid()) throw { code: "cancelled" };
        const runtime = await verify();
        return { status: "ready", at: Date.now(), report, runtime_revision: runtime };
      })
      .catch((error): Completed => ({ status: "failed", at: Date.now(), error }));
    entry = { state: { status: "pending" }, controller, consumers, result };
    entries.set(key, entry);
  }
  // A closed picker must not cancel a request still owned by another visible view.
  const leave = () => {
    entry.consumers.delete(live);
    if (!entry.consumers.size && entry.state.status === "pending") {
      if (entries.get(key) === entry) entries.delete(key);
      entry.controller.abort();
    }
  };
  entry.consumers.add(live);
  signal.addEventListener("abort", leave, { once: true });
  try {
    const state = await entry.result;
    if (!live() || entries.get(key) !== entry) throw { code: "cancelled" };
    if (state.status === "ready" && runtime_revision !== undefined && state.runtime_revision !== runtime_revision) {
      throw { code: "config_conflict" };
    }
    entry.state = state;
    if (state.status === "failed") throw state.error;
    return state.report;
  } finally {
    signal.removeEventListener("abort", leave);
    leave();
  }
}
