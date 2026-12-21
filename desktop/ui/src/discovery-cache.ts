import { supportsMethod, validMainConnection } from "./protocol-helpers";
import { presetFor, productFor } from "./model-presets";
import { config_get, official_account_read, official_cli_check, official_models_discover, official_quota_read, provider_models_discover } from "./bridge";
import type {
  BridgeError, CatalogPage, CredentialView, OfficialAccountReport, OfficialCLICheckReport, QuotaReport,
  Negotiated, OfficialModelsDiscoverReport, OfficialModelsProduct, ProviderModelsDiscoverReport, ProviderView,
} from "./types";

export function localProduct(driver: string | undefined, mode?: string): OfficialModelsProduct | undefined {
  if (driver === "antigravity" && mode === undefined) return driver;
  if (mode === "local" && (driver === "codex" || driver === "claude" || driver === "antigravity")) return driver;
}

export function canDiscover(ack: Negotiated | undefined) {
  return !!ack && validMainConnection(ack) && ack.mode === "persistent" && supportsMethod(ack, "config_apply")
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
  onQuotaRevision?(revision: string): void;
}

export type DiscoveryReport = ProviderModelsDiscoverReport | OfficialModelsDiscoverReport;
export interface InspectionReports {
  models: DiscoveryReport;
  cli: OfficialCLICheckReport;
  account: OfficialAccountReport;
  quota: QuotaReport;
}
export type Operation = keyof InspectionReports;
type Report = InspectionReports[Operation];
type Completed<T> = { status: "ready"; at: number; report: T; runtime_revision: string | null }
  | { status: "failed"; at: number; error: unknown; previousQuota?: QuotaReport };
export type InspectionState<T> = { status: "idle" | "pending" } | Completed<T>;
export type DiscoveryState = InspectionState<DiscoveryReport>;
type Entry = {
  id: string;
  operation: Operation;
  revision: string;
  source: string;
  runtime: string | null | undefined;
  state: InspectionState<Report>;
  controller: AbortController;
  consumers: Set<() => boolean>;
  result: Promise<Completed<Report>>;
};

type Observer = (id: string, operation: Operation, event: "pending" | "clear" | "changed") => void;
type Observation = Report | { state: "signed_out" };
type Login = { signedIn: boolean; method?: string; account?: string };
type Identity = { program?: string; version?: string; installation?: string; login?: Login };
type Connection = {
  instance: string;
  entries: Map<string, Entry>;
  identities: Map<string, Identity>;
  observers: Set<Observer>;
};

// A reconnect always has a new ACK, including reconnects to the same Core.
const connections = new WeakMap<Negotiated, Connection>();
function connection(ack: Negotiated) {
  let cache = connections.get(ack);
  if (cache && cache.instance !== ack.instance_id) {
    clearInspections(ack);
    cache = undefined;
  }
  if (!cache) {
    cache = { instance: ack.instance_id, entries: new Map(), identities: new Map(), observers: new Set() };
    connections.set(ack, cache);
  }
  return cache;
}

export function observeInspections(ack: Negotiated, observe: Observer) {
  const { observers } = connection(ack);
  observers.add(observe);
  return () => observers.delete(observe);
}

function invalidate(cache: Connection, match: (entry: Entry) => boolean, event: "clear" | "changed" = "changed") {
  for (const [key, entry] of [...cache.entries]) {
    if (!match(entry)) continue;
    cache.entries.delete(key);
    entry.controller.abort();
    for (const observe of [...cache.observers]) observe(entry.id, entry.operation, event);
  }
}

export function clearInspections(ack: Negotiated, id?: string, operation?: Operation, event: "clear" | "changed" = "clear") {
  const cache = connections.get(ack);
  if (!cache) return;
  if (!id && !operation) cache.identities.clear();
  else if (id && !operation) cache.identities.delete(id);
  invalidate(cache, entry => (!id || entry.id === id) && (!operation || entry.operation === operation), event);
}

export function retainQuotas(ack: Negotiated, revision: string, providers?: ReadonlyMap<string, unknown>) {
  const cache = connections.get(ack);
  if (cache) invalidate(cache, entry => entry.operation === "quota"
    && (entry.revision !== revision || !!providers && !providers.has(entry.id)), "clear");
}

// A quota read can confirm sign-in, but cannot identify the account. A
// masked account can disprove continuity, never prove it. Keep this local.
function loginOf(report: Observation): Login | undefined {
  if ("local" in report) return;
  if (report.state === "signed_out" || "login" in report && report.login === "none") return { signedIn: false };
  if (!("product" in report)) return;
  if (report.failure?.category === "authentication" || report.failure?.code === "not_authenticated") return { signedIn: false };
  if ("auth_type" in report && report.state === "ok") {
    const method = report.auth_type === "apiKey" ? "api_key" : report.auth_type;
    return { signedIn: true, ...(method !== "unknown" && { method }), account: JSON.stringify([report.masked_email, report.plan]) };
  }
  if ("models" in report && (report.login === "chatgpt" || report.login === "api_key")) {
    return { signedIn: true, method: report.login };
  }
  if ("groups" in report && report.product === "codex" && report.state === "ok") return { signedIn: true };
}

function observeIdentity(cache: Connection, id: string, operation: Operation, report: Observation, recheck: boolean) {
  const seen = cache.identities.get(id) ?? {};
  cache.identities.set(id, seen);
  const changed = (field: "program" | "installation", value: string) => {
    const previous = seen[field];
    seen[field] = value;
    return previous !== undefined && previous !== value;
  };
  if ("local" in report) {
    const { state, version, sha256 } = report.local;
    // The composer can have observed an installation before the first
    // version check in Settings.
    const replaced = !seen.program && seen.version && (state === "missing" || state === "unsafe"
      || state === "detected" && version !== seen.version);
    if (changed("program", JSON.stringify([state, version, sha256])) || replaced) {
      delete seen.installation;
      delete seen.version;
      delete seen.login;
      invalidate(cache, item => item.id === id && item.operation !== "cli");
    } else if (state === "missing" || state === "unsafe" || sha256 === "mismatch") {
      invalidate(cache, item => item.id === id && item.operation === "quota", "clear");
    }
    return;
  }
  if ("models" in report) {
    const program = report.programs.find(item => item.id === report.installation_id);
    const replaced = seen.version && program?.state === "verified" && program.version !== seen.version;
    if (program?.state === "verified") seen.version = program.version;
    else delete seen.version;
    if (changed("installation", report.installation_id ?? "") || replaced) {
      delete seen.program;
      delete seen.login;
      invalidate(cache, item => item.id === id && item.operation !== "models");
    } else if (report.state === "missing" || report.state === "unverified" || program && program.state !== "verified") {
      invalidate(cache, item => item.id === id && item.operation === "quota", "clear");
    }
  }
  const next = loginOf(report);
  if (!next) return;
  const previous = seen.login;
  const switched = previous ? previous.signedIn !== next.signedIn
    || previous.method && next.method && previous.method !== next.method
    || previous.account && next.account && previous.account !== next.account : !next.signedIn;
  if (!switched) {
    seen.login = { ...previous, ...next };
    return;
  }
  // A refresh triggered by a peer must not restart that same peer forever.
  // Keep a confirmed sign-out and back off a contradictory positive result.
  if (recheck && next.signedIn) throw { code: "config_conflict" };
  seen.login = next;
  invalidate(cache, item => item.id === id && item.operation !== operation && item.operation !== "cli");
}

export function inspectionLifetime(failed: boolean) {
  return failed ? 30_000 : 5 * 60_000;
}

export function inspectionExpiry(state: Completed<Report>) {
  if (state.status === "failed") {
    const code = (state.error as BridgeError)?.code;
    if (code === "forbidden" || code === "unsupported" || code === "unsupported_command" || code === "unsupported_driver"
      || code === "unsupported_profile" || code === "unknown_provider") return Infinity;
    return state.at + inspectionLifetime(true);
  }
  const report = state.report;
  if ("local" in report) {
    if (report.local.state === "unsupported") return Infinity;
    return state.at + inspectionLifetime(!!report.failure || report.local.state !== "detected" || report.upstream.state === "unknown");
  }
  if (report.state === "unsupported") return Infinity;
  const failed = !!report.failure || !["ok", "empty", "complete", "truncated"].includes(report.state);
  return state.at + inspectionLifetime(failed);
}

const methods = { cli: "official_cli_check", account: "official_account_read", quota: "official_quota_read" } as const;
export function permittedInspection(ack: Negotiated, operation: Operation, driver?: string) {
  if (!validMainConnection(ack) || ack.mode !== "persistent" || !supportsMethod(ack, "config_get")) return false;
  if (operation !== "models") return supportsMethod(ack, methods[operation]);
  return driver === "native" ? supportsMethod(ack, "provider_models_discover")
    : (driver === "codex" || driver === "claude" || driver === "antigravity") && canDiscover(ack);
}

export function supportsInspection(provider: ProviderView, operation: Operation, manual = false) {
  if (provider.enabled === false) return false;
  const product = localProduct(provider.driver, provider.auth_mode);
  switch (operation) {
    case "cli": return !!provider.driver && (provider.driver !== "acp" || provider.acp_profile === "kimi-code");
    case "account": return product === "codex" || product === "claude";
    case "quota": return provider.usage_access !== false && (product === "codex" || product === "antigravity");
    case "models": return !!product || !!provider.options && (manual || !!presetFor(provider)) && httpCredentialsReady(provider);
  }
}

function source(provider: ProviderView) {
  return JSON.stringify([productFor(provider) ?? presetFor(provider) ?? "http", provider.auth_mode, provider.executable]);
}

function key(id: string, operation: Operation, product: string | undefined, revision: string) {
  return JSON.stringify([id, operation, product ?? "http", revision]);
}

function cached(cache: Connection, name: string, runtime?: string | null) {
  const entry = cache.entries.get(name);
  if (!entry) return;
  const { state } = entry;
  if ("at" in state && Date.now() >= inspectionExpiry(state)) return;
  const basis = state.status === "ready" ? state.runtime_revision : entry.runtime;
  if (runtime !== undefined && basis !== undefined && basis !== runtime) return;
  return entry;
}

// Only saved-instance reports can supply effort evidence. Installation
// previews have no provider or revision and never enter this cache.
export function cachedOfficial(ack: Negotiated, id: string, product: OfficialModelsProduct,
  revision: string, basis: CatalogPage["basis"]) {
  if (!canDiscover(ack) || !revision) return;
  const runtime = basis === "saved" ? undefined : basis === "running" ? revision : null;
  const state = cached(connection(ack), key(id, "models", product, revision), runtime)?.state;
  if (state?.status === "ready" && "models" in state.report
      && (state.report.state === "ok" || state.report.state === "empty")) return state.report;
}

export function inspectionState<K extends Operation>({ ack, provider, saved_revision, runtime_revision }: SavedDiscoveryIdentity,
  operation: K): InspectionState<InspectionReports[K]> {
  if (saved_revision && permittedInspection(ack, operation, provider.driver ?? "native")
      && supportsInspection(provider, operation, true)) {
    const entry = cached(connection(ack), key(provider.id, operation, productFor(provider), saved_revision), runtime_revision);
    // The operation is part of the key.
    if (entry?.source === source(provider)) return entry.state as InspectionState<InspectionReports[K]>;
  }
  return { status: "idle" };
}

export function discoveryState(target: SavedDiscoveryIdentity): DiscoveryState {
  return inspectionState(target, "models");
}

// Only a confirmed, transient read failure may carry the old sample. It
// stays on the failure and cannot satisfy a successful cache lookup.
function previousQuota(entry: Entry | undefined, origin: string) {
  if (!entry || entry.source !== origin) return;
  const { state } = entry;
  if (state.status === "failed") return state.previousQuota;
  if (state.status === "ready" && "groups" in state.report && state.report.state === "ok" && !state.report.failure) {
    return state.report;
  }
}

function transientQuotaError({ code, failure }: BridgeError) {
  const transient = ["inspection_busy", "deadline_exceeded", "remote_unavailable", "rate_limited"].includes(code);
  if (!failure || failure.code === "command_failed") return transient;
  return (transient || code === "command_failed") && ["network", "proxy", "rate_limit", "upstream"].includes(failure.category);
}

function programInvalid({ code, failure }: Pick<BridgeError, "failure"> & { code?: string }) {
  return failure?.category === "version" || ["executable_missing", "executable_unsafe", "executable_unavailable", "version_mismatch"]
    .some(reason => reason === code || reason === failure?.code);
}

export async function inspectSaved<K extends Operation>(target: SavedDiscoveryTarget, operation: K,
  force = false, recheck = false): Promise<InspectionReports[K]> {
  const { ack, provider, saved_revision, runtime_revision, signal, current } = target;
  const instance = ack.instance_id;
  const { id: provider_id, driver } = provider;
  const product = localProduct(driver, provider.auth_mode);
  const origin = source(provider);
  const live = () => !signal.aborted && !document.hidden && current() && ack.instance_id === instance
    && permittedInspection(ack, operation, driver ?? "native") && supportsInspection(provider, operation, force)
    && source(provider) === origin;
  if (!live() || !saved_revision) throw { code: "cancelled" };
  if (runtime_revision != null && runtime_revision !== saved_revision) throw { code: "config_conflict" };
  const cache = connection(ack);
  const { entries } = cache;
  const name = key(provider_id, operation, productFor(provider), saved_revision);
  if (operation === "quota") {
    for (const [other, entry] of entries) {
      if (entry.id !== provider_id || entry.operation !== operation || other === name && entry.source === origin) continue;
      entries.delete(other);
      entry.controller.abort();
    }
  }
  async function verify() {
    const saved = await config_get({ params: { provider_id } });
    if (operation === "quota" && saved.saved_revision !== saved_revision) target.onQuotaRevision?.(saved.saved_revision);
    if (saved.provider?.enabled === false || operation === "quota" && saved.provider?.usage_access === false) throw { code: "forbidden" };
    if (saved.state !== "editable" || saved.saved_revision !== saved_revision || saved.provider?.id !== provider_id
      || source(saved.provider) !== origin || !supportsInspection(saved.provider, operation, force)) throw { code: "config_conflict" };
    if (saved.failure && operation === "models") throw { code: "credential_unavailable", failure: saved.failure };
    return saved.runtime_revision;
  }
  let entry = cached(cache, name, runtime_revision);
  if (entry?.source !== origin) entry = undefined;
  if (!force && entry?.state.status === "ready") {
    const runtime = await verify();
    if (!live() || entries.get(name) !== entry) throw { code: "cancelled" };
    if (runtime_revision !== undefined && runtime_revision !== runtime) throw { code: "config_conflict" };
    return entry.state.report as InspectionReports[K];
  }
  if (!entry || force && entry.state.status !== "pending") {
    // A new source supersedes old evidence without cancelling the consumer
    // that just verified the new declaration.
    const previous = operation === "quota" ? previousQuota(entries.get(name), origin) : undefined;
    entries.get(name)?.controller.abort();
    const controller = new AbortController();
    const consumers = new Set<() => boolean>();
    const valid = () => !controller.signal.aborted && [...consumers].some(consumer => consumer());
    const call = { ack, current: valid, signal: controller.signal };
    const params = { provider_id, expected_revision: saved_revision };
    const read = async (): Promise<Report> => {
      switch (operation) {
        case "cli": return official_cli_check({ ...call, params: { ...params, check_upstream: true } });
        case "account": return official_account_read({ ...call, params });
        case "quota": return official_quota_read({ ...call, params: { ...params, refresh: force } });
        default: return product
          ? official_models_discover({ ...call, params: { ...params, product, timeout_ms: 10000 } })
          : provider_models_discover({ ...call, params });
      }
    };
    const result = inspectionSlot<Completed<Report>>(provider_id, async () => {
      if (!valid()) throw { code: "cancelled" };
      const runtime = await verify();
      if (!valid()) throw { code: "cancelled" };
      if (runtime_revision !== undefined && runtime !== runtime_revision) throw { code: "config_conflict" };
      // A previous quota sample or a correlated Codex model error must still
      // belong to the same saved declaration when the reply arrives.
      const report = await read().catch((error: unknown) => {
        const problem = error as BridgeError;
        const signedOut = problem?.code === "auth_required" || problem?.failure?.code === "not_authenticated"
          || problem?.failure?.category === "authentication";
        const modelReceipt = operation === "models" && product === "codex" && problem?.correlation_id;
        if (operation !== "quota" && !modelReceipt && !signedOut && !programInvalid(problem)) throw error;
        return { error: problem, signedOut };
      });
      if (!valid()) throw { code: "cancelled" };
      if ("product" in report && report.product !== productFor(provider)) throw { code: "protocol_error" };
      const latest = await verify();
      if (!valid()) throw { code: "cancelled" };
      if (runtime_revision !== undefined && runtime_revision !== latest) throw { code: "config_conflict" };
      if (operation !== "quota" && programInvalid("error" in report ? report.error : report)) {
        invalidate(cache, item => item.id === provider_id && item.operation === "quota", "clear");
      }
      if ("error" in report) {
        const { error, signedOut } = report;
        if (signedOut) observeIdentity(cache, provider_id, operation, { state: "signed_out" }, recheck);
        if (!signedOut && previous && transientQuotaError(error)) {
          return { status: "failed", at: Date.now(), error, previousQuota: previous };
        }
        throw error;
      }
      observeIdentity(cache, provider_id, operation, report, recheck);
      return { status: "ready", at: Date.now(), report, runtime_revision: latest };
    }, operation === "models" ? product : undefined)
      .catch((error): Completed<Report> => ({ status: "failed", at: Date.now(), error }));
    entry = { id: provider_id, operation, revision: saved_revision, source: origin, runtime: runtime_revision,
      state: { status: "pending" }, controller, consumers, result };
    entries.set(name, entry);
    for (const observer of [...cache.observers]) observer(provider_id, operation, "pending");
  }
  // Consumers own cancellation independently, even when one is a send check.
  const leave = () => {
    entry.consumers.delete(live);
    if (!entry.consumers.size && entry.state.status === "pending") {
      if (entries.get(name) === entry) entries.delete(name);
      entry.controller.abort();
    }
  };
  entry.consumers.add(live);
  signal.addEventListener("abort", leave, { once: true });
  try {
    const state = await entry.result;
    if (!live() || entries.get(name) !== entry) throw { code: "cancelled" };
    if (state.status === "ready" && runtime_revision !== undefined && state.runtime_revision !== runtime_revision) {
      throw { code: "config_conflict" };
    }
    entry.state = state;
    if (state.status === "failed") throw state.error;
    return state.report as InspectionReports[K];
  } finally {
    signal.removeEventListener("abort", leave);
    leave();
  }
}

export function discoverSaved(target: SavedDiscoveryTarget, force = false) {
  return inspectSaved(target, "models", force);
}
