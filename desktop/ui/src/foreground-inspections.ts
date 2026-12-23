import { displayReport, inspectionSnapshot, observeInspections, permittedInspection,
  type InspectionReports, type InspectionState, type InspectionTarget, type Operation } from "./discovery-cache";
import { refreshInspection } from "./provider-refresh";

// Views subscribe to the application cache. Only a user-initiated force
// refresh can start work here. Disposing the view never cancels the ticket.
export function watchInspection<K extends Operation>(target: InspectionTarget & { current(): boolean }, operation: K,
  render: (state: InspectionState<InspectionReports[K]>) => void, automatic = true) {
  const { ack, id, driver, current } = target;
  const instance = ack.instance_id;
  let disposed = false;
  let manual: Promise<void> | undefined;
  const live = () => !disposed && current() && ack.instance_id === instance;
  const snapshot = () => inspectionSnapshot(target, operation);
  function paint() {
    if (live()) render(snapshot()?.state ?? { status: "idle" });
  }
  const unsubscribe = observeInspections(ack, (provider, item) => {
    if (provider === id && item === operation) paint();
  });

  function refresh(force = false, _recheck = false): Promise<void> {
    if (!live()) return Promise.resolve();
    const pending = manual ?? snapshot()?.pending;
    if (pending || !force || !permittedInspection(ack, operation, driver)) {
      paint();
      return pending ?? Promise.resolve();
    }
    const request: Promise<void> = refreshInspection(target, operation).catch((error: unknown) => {
      if (live()) render({ status: "failed", at: Date.now(), error });
    }).finally(() => { if (manual === request) manual = undefined; });
    manual = request;
    const previous = displayReport(snapshot()?.state ?? { status: "idle" });
    render({ status: "pending", ...(previous && { previous }) });
    return request;
  }
  return {
    refresh, automatic,
    get pending() { return manual ?? snapshot()?.pending; },
    get revision() { return snapshot()?.revision; },
    dispose() { disposed = true; unsubscribe(); },
  };
}
