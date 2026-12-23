import { supportsMethod, validMainConnection } from "./protocol-helpers";
import { productFor } from "./model-presets";
import { currentCatalog, observeCatalogRevision } from "./provider-catalog";
import { config_get, official_account_read, official_cli_check, official_models_discover, official_quota_read, provider_models_discover } from "./bridge";
import type {
  BridgeError, CatalogPage, ConfigOperation, CredentialView, OfficialAccountReport, OfficialCLICheckReport, QuotaReport,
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
let quotaSlot = 0;

export function inspectionSlot<T>(provider: string, run: () => Promise<T>, product?: OfficialModelsProduct | "quota") {
  const keys = product === "quota" ? ["quota/" + quotaSlot++ % 2, provider]
    : product ? ["setup/" + product, provider] : [provider];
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

export type DiscoveryReport = ProviderModelsDiscoverReport | OfficialModelsDiscoverReport;
export interface InspectionReports {
  models: DiscoveryReport;
  cli: OfficialCLICheckReport;
  account: OfficialAccountReport;
  quota: QuotaReport;
}
export type Operation = keyof InspectionReports;
type Report = InspectionReports[Operation];
type Completed<T> = { status: "ready"; at: number; report: T; displayOnly?: true }
  | { status: "failed"; at: number; error: unknown; previous?: T };
export type InspectionState<T> = { status: "idle" } | { status: "pending"; previous?: T } | Completed<T>;
export type DiscoveryState = InspectionState<DiscoveryReport>;
type Approval = { id: string; current(): boolean };
type Entry = {
  id: string;
  operation: Operation;
  revision: string;
  source: string;
  driver: string;
  main: string;
  runtime: string | null | undefined;
  approval: Approval | undefined;
  state: InspectionState<Report>;
  controller: AbortController;
  started: boolean;
  completed: number;
  result: Promise<void>;
};

// A batch may reach a queued instance after a concurrent manual read has
// already finished. Count that read once even when its result was empty.
let completed = 0;
export function inspectionSequence() { return completed; }

type Observer = (id: string, operation: Operation) => void;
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

function notify(cache: Connection, entry: Entry) {
  for (const observe of [...cache.observers]) observe(entry.id, entry.operation);
}

function invalidate(cache: Connection, match: (entry: Entry) => boolean, cancel = false) {
  for (const [key, entry] of [...cache.entries]) {
    if (!match(entry)) continue;
    // A provider's other checks may still be waiting for its slot. They
    // verify the declaration when they start, but must lose any old display.
    if (!cancel && !entry.started) entry.state = { status: "pending" };
    else {
      cache.entries.delete(key);
      entry.controller.abort();
    }
    notify(cache, entry);
  }
}

export function clearInspections(ack: Negotiated, id?: string, operation?: Operation) {
  const cache = connections.get(ack);
  if (!cache) return;
  if (!id && !operation) cache.identities.clear();
  else if (id && !operation) cache.identities.delete(id);
  invalidate(cache, entry => (!id || entry.id === id) && (!operation || entry.operation === operation), true);
}

export function recheckApprovals(ack: Negotiated, id?: string) {
  const cache = connections.get(ack);
  if (cache) invalidate(cache, entry => !!entry.approval && (id === undefined || entry.approval.id === id)
    && !entry.approval.current(), true);
}

// A storage event can arrive after the slot opens or the response returns.
// A failed read must also release the pending entry, even without an event.
function approved(cache: Connection, entry: Entry) {
  if (!entry.approval || entry.approval.current()) return true;
  invalidate(cache, item => item === entry, true);
  return false;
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

function observeIdentity(cache: Connection, id: string, operation: Operation, report: Observation) {
  const seen = cache.identities.get(id) ?? {};
  cache.identities.set(id, seen);
  const discardPrevious = () => {
    const state = cache.entries.get(key(id, operation))?.state;
    if (state?.status === "pending") delete state.previous;
  };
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
      discardPrevious();
      delete seen.installation;
      delete seen.version;
      delete seen.login;
      invalidate(cache, item => item.id === id && item.operation !== "cli");
    } else if (state === "missing" || state === "unsafe" || sha256 === "mismatch") {
      invalidate(cache, item => item.id === id && item.operation !== "cli");
    }
    return;
  }
  if ("models" in report) {
    const program = report.programs.find(item => item.id === report.installation_id);
    const replaced = seen.version && program?.state === "verified" && program.version !== seen.version;
    if (program?.state === "verified") seen.version = program.version;
    else delete seen.version;
    if (changed("installation", report.installation_id ?? "") || replaced) {
      discardPrevious();
      delete seen.program;
      delete seen.login;
      invalidate(cache, item => item.id === id && item.operation !== "models");
    } else if (report.state === "missing" || report.state === "unverified" || program && program.state !== "verified") {
      discardPrevious();
      invalidate(cache, item => item.id === id && item.operation !== "models");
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
  seen.login = next;
  discardPrevious();
  invalidate(cache, item => item.id === id && item.operation !== operation && item.operation !== "cli");
}

const methods = { cli: "official_cli_check", account: "official_account_read", quota: "official_quota_read" } as const;
export function permittedInspection(ack: Negotiated, operation: Operation, driver?: string) {
  if (!validMainConnection(ack) || ack.mode !== "persistent" || !supportsMethod(ack, "config_get")) return false;
  if (operation !== "models") return supportsMethod(ack, methods[operation]);
  return driver === "native" ? supportsMethod(ack, "provider_models_discover")
    : (driver === "codex" || driver === "claude" || driver === "antigravity") && canDiscover(ack);
}

export function supportsInspection(provider: ProviderView, operation: Operation) {
  if (provider.enabled === false) return false;
  const product = localProduct(provider.driver, provider.auth_mode);
  switch (operation) {
    case "cli": return !!provider.driver && (provider.driver !== "acp" || provider.acp_profile === "kimi-code");
    case "account": return product === "codex" || product === "claude";
    case "quota": return provider.usage_access !== false && (product === "codex" || product === "antigravity");
    case "models": return !!product || !!provider.options && !provider.options.url_redacted && httpCredentialsReady(provider);
  }
}

function source(provider: ProviderView) {
  return JSON.stringify([productFor(provider), provider.auth_mode, provider.executable, provider.env,
    provider.type, provider.protocol, provider.options]);
}

function key(id: string, operation: Operation) {
  return operation + "/" + id;
}

export type InspectionTarget = {
  ack: Negotiated;
  id: string;
  driver?: string;
  revision?: string | undefined;
  basis?: CatalogPage["basis"] | "active";
  main?: string;
};

export function inspectionSnapshot<K extends Operation>(target: InspectionTarget, operation: K, display = true) {
  const { ack, id, driver, revision, basis, main } = target;
  const owner = currentCatalog(ack);
  const cache = connections.get(ack);
  const entry = cache?.entries.get(key(id, operation));
  if (!owner || !cache || !entry || !approved(cache, entry) || !permittedInspection(ack, operation, entry.driver)
    || owner.revision !== entry.revision || revision !== undefined && revision !== entry.revision
    || driver && driver !== entry.driver || main !== undefined && main !== entry.main
    || basis === "prospective" && (entry.runtime !== null || owner.runtime !== null)
    || basis === "running" && owner.runtime !== entry.revision
    || (basis === "active" || basis === "running") && owner.runtime !== entry.runtime
      && !(display && entry.runtime === null && owner.runtime === entry.revision)) return;
  // The operation is part of the key.
  return { state: entry.state as InspectionState<InspectionReports[K]>, revision: entry.revision,
    pending: entry.state.status === "pending" ? entry.result : undefined };
}

export function displayReport<T>(state: InspectionState<T>) {
  return state.status === "ready" ? state.report : state.status === "idle" ? undefined : state.previous;
}

// Presentation may keep a previous success. Only a recent, successful read of
// this exact saved instance is evidence for a dynamic reasoning level.
export function cachedOfficial(ack: Negotiated, id: string, product: OfficialModelsProduct,
  revision: string, basis: CatalogPage["basis"], display = false) {
  if (!canDiscover(ack) || !revision) return;
  const state = inspectionSnapshot({ ack, id, driver: product, revision, basis }, "models", display)?.state;
  if (!state) return;
  const report = displayReport(state);
  if (!report || !("models" in report) || report.failure || report.provider_id !== id || report.product !== product
    || report.state !== "ok" && report.state !== "empty") return;
  if (display) return report;
  if (state.status !== "ready" || state.displayOnly || report.expected_revision !== revision) return;
  const age = Date.now() - Math.min(state.at, Date.parse(report.checked_at));
  if (age >= 0 && age < 5 * 60_000) return report;
}

export function discoveryState({ ack, provider, saved_revision }: SavedDiscoveryIdentity): DiscoveryState {
  const entry = connections.get(ack)?.entries.get(key(provider.id, "models"));
  if (entry?.source === source(provider) && supportsInspection(provider, "models")) {
    const target = { ack, id: provider.id, revision: saved_revision };
    const state = inspectionSnapshot(target, "models")?.state;
    if (state) return state;
  }
  return { status: "idle" };
}

function lastSuccess(entry: Entry) {
  const report = displayReport(entry.state);
  if (!report || report.failure) return;
  if ("local" in report) return report.local.state === "detected" && report.upstream.state !== "unknown" ? report : undefined;
  if (["ok", "empty", "complete", "truncated"].includes(report.state)) return report;
}

function transient({ code, failure }: Pick<BridgeError, "failure"> & { code?: string }) {
  if (code === "auth_required" || code === "forbidden" || code === "config_conflict"
    || failure?.category === "authentication" || failure?.category === "permission") return false;
  if (failure && ["network", "proxy", "rate_limit", "upstream"].includes(failure.category)) return true;
  return ["inspection_busy", "deadline_exceeded", "remote_unavailable", "rate_limited", "timeout"]
    .some(reason => reason === code || reason === failure?.code);
}

function programInvalid({ code, failure }: Pick<BridgeError, "failure"> & { code?: string }) {
  return failure?.category === "version" || ["executable_missing", "executable_unsafe", "executable_unavailable", "version_mismatch"]
    .some(reason => reason === code || reason === failure?.code);
}

// Only a confirmed local patch can prove which sources and grants survived.
// Carry the original reports (and any failure marker), never the old request,
// revision-bound write authority or dynamic effort evidence.
export function retainInspectionDisplays(ack: Negotiated, before: string, revision: string, ops: readonly ConfigOperation[]) {
  const cache = connections.get(ack);
  if (!cache || before !== currentCatalog(ack)?.revision || before === revision) return;
  const unchanged = (entry: Entry) => ops.every(op => op.op === "put_model" || op.op === "delete_model"
    || op.op === "set_binding" || "provider_id" in op && op.provider_id !== entry.id || op.op === "put_provider"
      && Object.keys(op.fields).every(field => ["display_name", "model_ids", "model_efforts", "supported_efforts"].includes(field)
        || field === "usage_access" && entry.operation !== "quota"));
  const binding = ops.find(op => op.op === "set_binding" && op.slot === "main");
  const retained: { entry: Entry; identity: Identity | undefined }[] = [];
  for (const entry of cache.entries.values()) {
    if (entry.revision !== before || !unchanged(entry) || !permittedInspection(ack, entry.operation, entry.driver)) continue;
    const report = lastSuccess(entry);
    if (!report) continue;
    const state: Completed<Report> = entry.state.status === "failed" ? entry.state
      : { status: "ready", report, at: Date.parse(report.checked_at), displayOnly: true };
    const main = binding?.op === "set_binding" ? binding.ref : entry.main;
    retained.push({ identity: cache.identities.get(entry.id), entry: {
      ...entry, main, revision, runtime: null, state, started: true, completed: 0, controller: new AbortController(), result: Promise.resolve(),
    } });
  }
  observeCatalogRevision(ack, revision);
  for (const { entry, identity } of retained) {
    if (identity) cache.identities.set(entry.id, identity);
    cache.entries.set(key(entry.id, entry.operation), entry);
    notify(cache, entry);
  }
}

// The connection owns the whole operation, including its queue slot. A menu
// closing or switching projects only removes a subscriber.
export function inspectSaved(target: SavedDiscoveryIdentity & { main: string }, operation: Operation,
  manual = false, since = completed, approval?: Approval): Promise<void> {
  const { ack, provider, saved_revision, runtime_revision, main } = target;
  const owner = currentCatalog(ack);
  const driver = provider.driver ?? "native";
  if (!owner || owner.revision !== saved_revision || !permittedInspection(ack, operation, driver)
    || !supportsInspection(provider, operation)) return Promise.reject({ code: "cancelled" });
  const { id: provider_id } = provider;
  const product = localProduct(provider.driver, provider.auth_mode);
  const origin = source(provider);
  const cache = connection(ack);
  const name = key(provider_id, operation);
  const existing = cache.entries.get(name);
  const same = existing?.revision === saved_revision && existing.source === origin && approved(cache, existing);
  if (existing && same && (existing.state.status === "pending" || existing.completed > since)) return existing.result;
  if (existing && !same) existing.controller.abort();
  const previous = existing && same ? lastSuccess(existing) : undefined;
  const controller = new AbortController();
  const generation = owner.generation;
  const valid = () => !controller.signal.aborted && currentCatalog(ack) === owner && generation === owner.generation
    && cache.entries.get(name) === entry && permittedInspection(ack, operation, driver) && approved(cache, entry);
  const call = { ack, current: valid, signal: controller.signal };
  const invalidateProgram = () => invalidate(cache, item => item.id === provider_id
    && item.operation !== operation && item.operation !== "cli");
  const params = { provider_id, expected_revision: saved_revision };
  async function verify() {
    const saved = await config_get({ params: { provider_id } });
    if (!valid()) throw { code: "cancelled" };
    observeCatalogRevision(ack, saved.saved_revision, saved.runtime_revision);
    if (!valid() || saved.state !== "editable" || saved.saved_revision !== saved_revision || saved.main !== main
      || saved.provider?.id !== provider_id || source(saved.provider) !== origin) throw { code: "config_conflict" };
    if (!supportsInspection(saved.provider, operation)) throw { code: "forbidden" };
    if (saved.failure && operation === "models") throw { code: "credential_unavailable", failure: saved.failure };
    return saved.runtime_revision;
  }
  const read = (): Promise<Report> => {
    switch (operation) {
      case "cli": return official_cli_check({ ...call, params: { ...params, check_upstream: true } });
      case "account": return official_account_read({ ...call, params });
      case "quota": return official_quota_read({ ...call, params: { ...params, refresh: manual } });
      case "models": return product
        ? official_models_discover({ ...call, params: { ...params, product, timeout_ms: 10000 } })
        : provider_models_discover({ ...call, params });
    }
  };
  const entry: Entry = {
    id: provider_id, operation, revision: saved_revision, source: origin, driver, main, runtime: runtime_revision, approval,
    state: { status: "pending", ...(previous && { previous }) }, controller, started: false, completed: 0,
    result: inspectionSlot(provider_id, async () => {
      if (!valid()) return;
      entry.started = true;
      let verified = false;
      try {
        entry.runtime = await verify();
        if (!valid()) return;
        const response = await read().then(report => ({ report }), (error: BridgeError) => ({ error }));
        if (!valid()) return;
        // A launch can promote a prospective catalog while this is in flight.
        // Validate again, but do not turn that earlier read into running evidence.
        await verify();
        if (!valid()) return;
        verified = true;
        if ("error" in response) throw response.error;
        const { report } = response;
        if ("product" in report && report.product !== productFor(provider)) throw { code: "protocol_error" };
        if (programInvalid(report)) invalidateProgram();
        observeIdentity(cache, provider_id, operation, report);
        if (entry.state.status === "pending" && entry.state.previous && !programInvalid(report) && (transient(report)
          || "local" in report && report.upstream.state === "unknown" && report.local.state === "detected"
            && "local" in entry.state.previous && entry.state.previous.local.version === report.local.version
            && entry.state.previous.compatibility === report.compatibility
            && entry.state.previous.local.sha256 === report.local.sha256)) throw report;
        entry.state = { status: "ready", at: Date.now(), report };
      } catch (error) {
        if (!valid()) return;
        const problem: BridgeError = error && typeof error === "object" ? error as BridgeError : { code: "command_failed" };
        if (programInvalid(problem)) invalidateProgram();
        if (problem.code === "auth_required" || problem.failure?.code === "not_authenticated"
          || problem.failure?.category === "authentication") observeIdentity(cache, provider_id, operation, { state: "signed_out" });
        const keep = verified && entry.state.status === "pending" && entry.state.previous
          && (transient(problem) || "local" in problem) ? entry.state.previous : undefined;
        entry.state = { status: "failed", at: Date.now(), error, ...(keep && { previous: keep }) };
      }
      if (valid()) {
        entry.completed = ++completed;
        notify(cache, entry);
      }
    }, operation === "models" ? product : operation === "quota" ? "quota" : undefined),
  };
  cache.entries.set(name, entry);
  notify(cache, entry);
  return entry.result;
}
