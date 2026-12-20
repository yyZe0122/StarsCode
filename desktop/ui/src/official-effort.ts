import { config_get, type WriteGuard } from "./bridge";
import { cachedOfficial, canDiscover, discoverSaved } from "./discovery-cache";
import { officialEffortDriver, offlineEffort, validThoughtLevel } from "./effort";
import { supportsMethod } from "./protocol-helpers";
import type { CatalogPage, Negotiated } from "./types";

// Local draft metadata only. A live choice stays tied to the connection and
// installation on which it was made, even if another one offers the same ID.
export interface EffortSource {
  ack: Negotiated;
  model: string;
  revision: string;
  installation: string;
  basis: CatalogPage["basis"];
}

export function stillReported(source: EffortSource, driver: string, model: string, level: string) {
  if (!officialEffortDriver(driver) || model !== source.model) return false;
  const slash = model.indexOf("/");
  const report = cachedOfficial(source.ack, model.slice(0, slash), driver, source.revision, source.basis);
  return report?.installation_id === source.installation
    && report.models.some(row => row.id === model.slice(slash + 1) && row.efforts?.includes(level));
}

// Only foreground actions may fill a missing report. Reads, projections and
// preflight never call this function. Core independently verifies the launch.
export async function verifyOfficialEffort({ ack, current }: WriteGuard, { driver, model, effort: override, source, basis, profile }: {
  driver: string; model: string; effort?: string | undefined; source?: EffortSource | undefined;
  basis?: CatalogPage["basis"]; profile?: boolean;
}): Promise<boolean> {
  if (!officialEffortDriver(driver)) return true;
  if (!current() || source && (source.ack !== ack || source.model !== model)) return false;
  if (!supportsMethod(ack, "config_get")) return !override;
  const slash = model.indexOf("/");
  const provider_id = model.slice(0, slash);
  const key = model.slice(slash + 1);
  const config = await config_get({ params: { provider_id } }).catch(() => undefined);
  if (!config) return false;
  const { provider, saved_revision, runtime_revision } = config;
  if (!current() || config.state !== "editable" || provider?.id !== provider_id || provider.driver !== driver
    || provider.enabled === false || source && saved_revision !== source.revision
    || basis === "running" && runtime_revision !== saved_revision || basis === "prospective" && runtime_revision !== null) return false;
  const level = override ?? (provider.model_efforts && Object.hasOwn(provider.model_efforts, key)
    ? provider.model_efforts[key] : undefined);
  if (level === undefined) return true;
  if (!validThoughtLevel(level)) return false;
  const offline = offlineEffort(driver, level) && (!override || profile || provider.supported_efforts
    && Object.hasOwn(provider.supported_efforts, key) && provider.supported_efforts[key].includes(level));
  if (offline && !source) return true;
  if (provider.auth_mode !== "local" || config.failure || !canDiscover(ack) || document.hidden) return false;
  const view = basis ?? (runtime_revision === null ? "prospective" : "running");
  const matches = (report: NonNullable<ReturnType<typeof cachedOfficial>>) =>
    current() && canDiscover(ack) && report.state === "ok" && report.product === driver
    && report.provider_id === provider_id && report.expected_revision === saved_revision
    && (!source || report.installation_id === source.installation)
    && report.models.some(row => row.id === key && row.efforts?.includes(level));
  const cached = cachedOfficial(ack, provider_id, driver, saved_revision, view);
  if (cached) return matches(cached);
  if (offline) return true;
  const controller = new AbortController();
  const hide = () => { if (document.hidden) controller.abort(); };
  document.addEventListener("visibilitychange", hide);
  try {
    const report = await discoverSaved({ ack, provider, saved_revision, current, signal: controller.signal,
      ...(basis !== "saved" && { runtime_revision }) });
    return !controller.signal.aborted && "models" in report && matches(report);
  } catch {
    return false;
  } finally {
    document.removeEventListener("visibilitychange", hide);
  }
}
