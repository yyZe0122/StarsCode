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
  revision?: string;
  basis?: CatalogPage["basis"] | "active";
  main?: string;
  current(): boolean;
}

// One subscription per visible control. The shared cache owns the ticket,
// so closing a menu only withdraws that menu's interest in the result.
export function watchInspection<K extends Operation>(target: Target, operation: K,
  render: (state: InspectionState<InspectionReports[K]>) => void, automatic = true) {
  const { ack, id, driver, revision, basis = "saved", main, current } = target;
  const instance = ack.instance_id;
  let disposed = false;
  let timer: number | undefined;
  let pending: AbortController | undefined;
  const live = () => !disposed && current() && !document.hidden && ack.instance_id === instance
    && permittedInspection(ack, operation, driver);

  function pause() {
    if (timer !== undefined) window.clearTimeout(timer);
    timer = undefined;
    pending?.abort();
    pending = undefined;
  }

  async function refresh(force = false, recheck = false) {
    if (disposed || !current() || document.hidden || pending || !force && !automatic) return;
    if (!live()) return clearInspections(ack, id, operation);
    pause();
    const controller = new AbortController();
    pending = controller;
    const valid = () => pending === controller && live();
    let identity: SavedDiscoveryIdentity | undefined;
    let state: InspectionState<InspectionReports[K]>;
    render({ status: "pending" });
    try {
      const config = await config_get({ params: { provider_id: id } });
      if (!valid()) return;
      const { provider, saved_revision, runtime_revision } = config;
      if (config.state !== "editable" || !saved_revision || provider?.id !== id || provider.enabled === false) {
        clearInspections(ack, id);
        if (live()) render({ status: "failed", at: Date.now(), error: { code: provider?.enabled === false ? "forbidden" : "config_conflict" } });
        return;
      }
      if (revision !== undefined && revision !== saved_revision || main !== undefined && main !== config.main
        || driver && (provider.driver ?? "native") !== driver) throw { code: "config_conflict" };
      const expected = basis === "prospective" || basis === "active" && runtime_revision === null ? null : saved_revision;
      if (basis !== "saved" && runtime_revision !== expected) throw { code: "config_conflict" };
      if (!supportsInspection(provider, operation, force) || operation === "models" && config.failure) {
        const error = operation === "quota" && provider.usage_access === false ? { code: "forbidden" }
          : operation === "models" && config.failure ? { code: "credential_unavailable", failure: config.failure } : undefined;
        if (error || !supportsInspection(provider, operation, true)) clearInspections(ack, id, operation);
        if (live()) render(error ? { status: "failed", at: Date.now(), error } : { status: "idle" });
        return;
      }
      identity = { ack, provider, saved_revision, ...(basis !== "saved" && { runtime_revision: expected }) };
      await inspectSaved({ ...identity, signal: controller.signal, current: valid }, operation, force, recheck);
      if (!valid()) return;
      state = inspectionState(identity, operation);
    } catch (error) {
      if (!valid()) return;
      const cached = identity && inspectionState(identity, operation);
      state = cached?.status === "failed" ? cached : { status: "failed", at: Date.now(), error };
    } finally {
      if (pending === controller) pending = undefined;
    }
    if (!live()) return;
    render(state);
    if (!automatic || !live() || !("at" in state)) return;
    const due = inspectionExpiry(state);
    if (Number.isFinite(due)) timer = window.setTimeout(() => void refresh(), Math.max(0, due - Date.now()));
  }

  const unsubscribe = observeInspections(ack, (provider, item, event) => {
    if (provider !== id || item !== operation || disposed || !current()) return;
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
    refresh,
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
