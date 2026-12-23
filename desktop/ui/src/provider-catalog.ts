import { config_catalog, config_get } from "./bridge";
import { supportsMethod, validMainConnection } from "./protocol-helpers";
import { validCatalogContinuity } from "./shared-wire";
import type { BridgeError, CatalogItem, CatalogPage, CatalogView, ConfigView, Negotiated } from "./types";

type Snapshot = { page: CatalogPage; revision: string | undefined };
type Progress = (pages: number) => void;
type Session = {
  ack: Negotiated;
  instance: string;
  revision: string | undefined;
  runtime: string | null | undefined;
  generation: number;
  pages: Map<CatalogView, Promise<Snapshot>>;
  checking: Promise<ConfigView> | undefined;
  listeners: Set<() => void>;
  invalidate(): void;
};
let session: Session | undefined;

export function connectCatalog(ack: Negotiated | undefined, invalidate: () => void) {
  session = ack && validMainConnection(ack) && ack.mode === "persistent" && supportsMethod(ack, "config_get")
    ? { ack, instance: ack.instance_id, revision: undefined, runtime: undefined, generation: 0,
      pages: new Map(), checking: undefined, listeners: new Set(), invalidate } : undefined;
}

export function onCatalogChange(ack: Negotiated, listener: () => void) {
  const owner = currentCatalog(ack);
  owner?.listeners.add(listener);
  return () => owner?.listeners.delete(listener);
}

export function currentCatalog(ack: Negotiated) {
  return session?.ack === ack && session.instance === ack.instance_id && validMainConnection(ack)
    && supportsMethod(ack, "config_get") ? session : undefined;
}

// The saved revision covers the active JSON and env. Core may also withdraw
// the running snapshot when a referenced file changes outside that revision.
export function observeCatalogRevision(ack: Negotiated, revision?: string, runtime?: string | null) {
  const owner = currentCatalog(ack);
  if (!owner) return false;
  const changed = !revision || owner.revision !== undefined && owner.revision !== revision
    || runtime === null && !!owner.runtime;
  const activated = owner.runtime === null && !!runtime;
  if (changed) {
    owner.generation++;
    owner.pages.clear();
    owner.checking = undefined;
    owner.runtime = undefined;
    owner.invalidate();
  }
  if (runtime !== undefined && runtime !== owner.runtime) owner.pages.delete("running");
  owner.revision = revision;
  if (runtime !== undefined) owner.runtime = runtime;
  if (changed || activated) for (const listener of [...owner.listeners]) listener();
  return changed;
}

export async function catalog(view: CatalogView, cursor?: string) {
  const page = await config_catalog({ params: cursor ? { view, cursor } : { view } });
  if (page.view !== view || (view === "saved" ? page.basis !== "saved"
    : page.basis !== "running" && page.basis !== "prospective")) throw { code: "protocol_error" };
  return page;
}

// Core binds each cursor to the view, basis and revision. The first and last
// checks also protect a single page, which has no cursor or revision field.
async function pages(view: CatalogView, current: () => boolean, ack?: Negotiated, progress?: Progress) {
  const items = new Map<string, CatalogItem>();
  let first: CatalogPage | undefined;
  let cursor: string | undefined;
  let count = 0;
  const seen = new Set<string>();
  do {
    if (!current()) throw { code: "cancelled" };
    const page = await catalog(view, cursor);
    if (!current()) throw { code: "cancelled" };
    first ??= page;
    if (first.basis !== page.basis || first.main !== page.main
      || JSON.stringify(first.models) !== JSON.stringify(page.models)) throw { code: "config_conflict" };
    for (const item of page.items) {
      if (ack && !validCatalogContinuity(item.capabilities, ack)) throw { code: "protocol_error" };
      items.set(JSON.stringify([item.driver, item.provider_id, item.model]), item);
    }
    cursor = page.next_cursor;
    if (cursor) {
      if (seen.has(cursor)) throw { code: "protocol_error" };
      seen.add(cursor);
      progress?.(++count);
    }
  } while (cursor);
  delete first.next_cursor;
  first.items = [...items.values()];
  return first;
}

async function check(owner: Session, afterPages = false) {
  const generation = owner.generation;
  // A read that started before the last page cannot certify that page.
  const pending = afterPages ? config_get({ params: {} }) : (owner.checking ??= config_get({ params: {} }));
  try {
    const config = await pending;
    if (owner !== currentCatalog(owner.ack) || generation !== owner.generation) throw { code: "config_conflict" };
    observeCatalogRevision(owner.ack, config.saved_revision, config.runtime_revision);
    if (config.state === "invalid" || !config.saved_revision) throw { code: "config_invalid", failure: config.failure };
    return config;
  } finally {
    if (owner.checking === pending) owner.checking = undefined;
  }
}

export async function catalogSnapshot(view: CatalogView, current: () => boolean, progress?: Progress,
  restart = true, ack = session?.ack, force = false): Promise<Snapshot | undefined> {
  if (!current()) return;
  try {
    if (!ack || ack.mode === "ephemeral") {
      const page = await pages(view, current, ack, progress);
      return { page, revision: undefined };
    }
    const owner = currentCatalog(ack);
    if (!owner) throw { code: "cancelled" };
    const before = await check(owner);
    if (!current()) return;
    const generation = owner.generation;
    const valid = () => currentCatalog(ack) === owner && generation === owner.generation;
    let read = owner.pages.get(view);
    if (!read || force && !loading.has(read)) {
      const previous = read;
      read = (async () => {
        const page = await pages(view, valid, ack, count => { if (current()) progress?.(count); });
        const after = await check(owner, true);
        if (!valid() || after.saved_revision !== before.saved_revision || page.main !== after.main ||
          view === "running" && (after.runtime_revision !== before.runtime_revision
            || after.runtime_revision !== (page.basis === "running" ? after.saved_revision : null))) {
          throw { code: "config_conflict" };
        }
        return { page, revision: after.saved_revision };
      })();
      loading.add(read);
      owner.pages.set(view, read);
      const done = read;
      void read.then(() => loading.delete(done), (error: BridgeError) => {
        loading.delete(done);
        if (owner.pages.get(view) !== done) return;
        if (previous && valid() && error?.code !== "config_conflict") owner.pages.set(view, previous);
        else owner.pages.delete(view);
      });
    }
    const snapshot = await read;
    if (!current()) return;
    if (!valid() || owner.pages.get(view) !== read) throw { code: "config_conflict" };
    return snapshot;
  } catch (error) {
    if (!current()) return;
    if (restart && (error as BridgeError)?.code === "config_conflict") return catalogSnapshot(view, current, progress, false, ack);
    throw error;
  }
}

const loading = new WeakSet<Promise<Snapshot>>();

export async function readCatalog(view: CatalogView, current: () => boolean, progress?: Progress, restart = true, ack?: Negotiated) {
  return (await catalogSnapshot(view, current, progress, restart, ack))?.page;
}
