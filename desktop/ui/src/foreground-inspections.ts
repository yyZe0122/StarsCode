import { config_get } from "./bridge";
import {
  clearInspections, inspectSaved, inspectionExpiry, inspectionState, observeInspections, permittedInspection, supportsInspection,
  type InspectionReports, type InspectionState, type Operation, type SavedDiscoveryIdentity,
} from "./discovery-cache";
import type { CatalogPage, Negotiated } from "./types";

interface Target {
  ack: Negotiated;
  id: string;
  driver?: string;
  revision?: string | undefined;
  basis?: CatalogPage["basis"] | "active";
  main?: string;
  current(): boolean;
}

// Include the saved declaration in the two concurrent quota reads. Timers,
// page restores and manual refreshes all use the same queue.
const waiting: (() => void)[] = [];
let active = 0;
async function quotaSlot(read: () => Promise<void>) {
  if (active < 2) active++;
  else await new Promise<void>(resolve => waiting.push(resolve));
  try { await read(); }
  finally {
    const next = waiting.shift();
    if (next) next();
    else active--;
  }
}

// One subscription per visible control. The shared cache owns the ticket,
// so closing a menu only withdraws that menu's interest in the result.
export function watchInspection<K extends Operation>(target: Target, operation: K,
  render: (state: InspectionState<InspectionReports[K]>) => void, automatic = true) {
  const { ack, id, driver, basis = "saved", main, current } = target;
  const instance = ack.instance_id;
  let disposed = false;
  let timer: number | undefined;
  let pending: { controller: AbortController; promise: Promise<void> } | undefined;
  let revision: string | undefined;
  let clearing = false;
  const live = () => !disposed && current() && !document.hidden && ack.instance_id === instance
    && permittedInspection(ack, operation, driver);

  function pause() {
    if (timer !== undefined) window.clearTimeout(timer);
    timer = undefined;
    pending?.controller.abort();
    pending = undefined;
  }

  function refresh(force = false, recheck = false): Promise<void> {
    if (disposed || !current() || document.hidden || !force && !automatic) return Promise.resolve();
    if (!live()) {
      pause();
      clearInspections(ack, id, operation);
      return Promise.resolve();
    }
    if (pending) return pending.promise;
    pause();
    const controller = new AbortController();
    revision = undefined;
    const run = () => read(controller, force, recheck);
    const promise = Promise.resolve().then(() => operation === "quota" ? quotaSlot(run) : run());
    pending = { controller, promise };
    render({ status: "pending" });
    return promise;
  }

  function withdraw(item?: Operation) {
    clearing = true;
    try { clearInspections(ack, id, item); }
    finally { clearing = false; }
  }

  async function read(controller: AbortController, force: boolean, recheck: boolean) {
    const valid = () => pending?.controller === controller && live();
    let identity: SavedDiscoveryIdentity | undefined;
    let state: InspectionState<InspectionReports[K]>;
    try {
      if (!valid()) return;
      const config = await config_get({ params: { provider_id: id } });
      if (!valid()) return;
      const { provider, saved_revision, runtime_revision } = config;
      revision = saved_revision;
      if (config.state !== "editable" || !saved_revision || provider?.id !== id || provider.enabled === false) {
        withdraw();
        if (live()) render({ status: "failed", at: Date.now(), error: { code: provider?.enabled === false ? "forbidden" : "config_conflict" } });
        return;
      }
      if (target.revision !== undefined && target.revision !== saved_revision || main !== undefined && main !== config.main
        || driver && (provider.driver ?? "native") !== driver) throw { code: "config_conflict" };
      const expected = basis === "prospective" || basis === "active" && runtime_revision === null ? null : saved_revision;
      if (basis !== "saved" && runtime_revision !== expected) throw { code: "config_conflict" };
      if (!supportsInspection(provider, operation, force) || operation === "models" && config.failure) {
        const error = operation === "quota" && provider.usage_access === false ? { code: "forbidden" }
          : operation === "models" && config.failure ? { code: "credential_unavailable", failure: config.failure } : undefined;
        if (error || !supportsInspection(provider, operation, true)) withdraw(operation);
        if (live()) render(error ? { status: "failed", at: Date.now(), error } : { status: "idle" });
        return;
      }
      identity = { ack, provider, saved_revision, ...(basis !== "saved" && { runtime_revision: expected }) };
      await inspectSaved({ ...identity, signal: controller.signal, current: valid,
        onQuotaRevision(value) { if (valid()) revision = value; },
      }, operation, force, recheck);
      if (!valid()) return;
      state = inspectionState(identity, operation);
    } catch (error) {
      if (!valid()) return;
      const cached = identity && inspectionState(identity, operation);
      if (operation === "quota" && cached?.status !== "failed") withdraw(operation);
      state = cached?.status === "failed" ? cached : { status: "failed", at: Date.now(), error };
    } finally {
      if (pending?.controller === controller) pending = undefined;
    }
    if (!live()) return;
    render(state);
    if (!automatic || !live() || !("at" in state)) return;
    const due = inspectionExpiry(state);
    if (Number.isFinite(due)) timer = window.setTimeout(() => void refresh(), Math.max(0, due - Date.now()));
  }

  const unsubscribe = observeInspections(ack, (provider, item, event) => {
    if (provider !== id || item !== operation || disposed || clearing || !current()) return;
    if (event !== "pending") {
      pause();
      render({ status: "idle" });
      if (event === "clear") return;
    }
    // Join a peer's manual refresh as well as its automatic reads.
    if (automatic && !pending) void refresh(false, event === "changed");
  });
  function hide() {
    pause();
    if (current()) render({ status: "idle" });
  }
  function visible() {
    if (document.hidden) hide();
    else void refresh();
  }
  document.addEventListener("visibilitychange", visible);
  window.addEventListener("pagehide", hide);
  window.addEventListener("pageshow", visible);
  return {
    refresh, automatic,
    get pending() { return pending?.promise; },
    get revision() { return revision; },
    dispose() {
      disposed = true;
      pause();
      unsubscribe();
      document.removeEventListener("visibilitychange", visible);
      window.removeEventListener("pagehide", hide);
      window.removeEventListener("pageshow", visible);
    },
  };
}
