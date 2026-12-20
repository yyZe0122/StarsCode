import { t } from "./i18n";
import { createModelUsage } from "./model-usage";
import { mountQuotas, type QuotaSnapshot } from "./official-quotas";
import { action } from "./panel-home";
import type { createProfileUsage } from "./profile-usage";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import "./usage.css";

export function createUsageCenter(session: ThreadSession, roles: ReturnType<typeof createProfileUsage>, snapshot: QuotaSnapshot) {
  const panel = document.getElementById("usage-home")!;
  const tabs = Array.from(panel.querySelectorAll<HTMLButtonElement>('[role="tab"]'));
  const views = tabs.map(tab => document.getElementById(tab.getAttribute("aria-controls")!)!);
  const models = createModelUsage(session, views[1]);
  const list = element("div", "", "quota-list");
  const header = element("div", "", "overview-heading");
  header.append(element("h2", t("官方配额", "Official Quotas")),
    action("refresh", t("刷新全部配额", "Refresh all quotas"), () => select(0, false, true), "quiet"));
  views[0].append(header, list);
  let index = 0;
  const positions = tabs.map(() => 0);
  let restoring: ResizeObserver | undefined;
  let owner: (() => boolean) | undefined;
  let dispose: (() => void) | undefined;

  function leave() {
    if (panel.hidden) return;
    restoring?.disconnect();
    positions[index] = panel.scrollTop;
    owner = undefined;
    dispose?.();
    dispose = undefined;
    if (index === 2) roles.hide();
    if (index === 1) models.hide();
    views[index].hidden = true;
  }

  function select(next = index, focus = false, refresh = false) {
    if (!panel.hidden && next === index && !refresh && owner?.()) {
      if (focus) tabs[index].focus({ preventScroll: true });
      return;
    }
    leave();
    index = next;
    panel.hidden = views[index].hidden = false;
    tabs.forEach((tab, i) => {
      tab.tabIndex = i === index ? 0 : -1;
      tab.setAttribute("aria-selected", String(i === index));
    });
    if (focus) tabs[index].focus({ preventScroll: true });
    const { connection, workspace, caughtUp } = session;
    const selected = session.selectionGuard();
    const valid = index === 1 ? () => connection === session.connection && workspace === session.workspace
      : index === 0 ? () => selected() && caughtUp === session.caughtUp : selected;
    owner = valid;
    const current = () => owner === valid && valid() && !panel.hidden;
    if (index === 0) dispose = mountQuotas(session, list, current, { refresh }, snapshot);
    else if (index === 1) models.open(current);
    else void roles.reload();
    // Quota cards arrive asynchronously. Stop restoring as soon as the
    // previous position fits or the user scrolls elsewhere.
    const top = positions[index];
    panel.scrollTop = top;
    if (panel.scrollTop < top) {
      let last = panel.scrollTop;
      restoring = new ResizeObserver((_, observer) => {
        if (!current() || panel.scrollTop !== last) return observer.disconnect();
        panel.scrollTop = top;
        last = panel.scrollTop;
        if (last >= top) observer.disconnect();
      });
      restoring.observe(views[index]);
    }
  }

  function invalidate() {
    if (panel.hidden || index !== 0) return;
    restoring?.disconnect();
    owner = undefined;
    dispose?.();
    dispose = undefined;
    list.textContent = t("设置或会话已变化。请重新读取实例。", "Settings or session changed. Reload providers to check access.");
  }

  // Re-read local access after leaving Settings. The shared inspection
  // cache keeps a still-current quota from being fetched twice.
  const settings = document.getElementById("settings-panel")!;
  new MutationObserver(() => {
    if (settings.hasAttribute("open")) {
      snapshot();
      invalidate();
    } else if (!panel.hidden && index === 0) select(0);
  }).observe(settings, { attributeFilter: ["open"] });

  tabs.forEach((tab, i) => {
    tab.onclick = () => { if (i !== index || !owner) select(i, true); };
    tab.onkeydown = event => {
      if (event.isComposing) return;
      const next = event.key === "ArrowLeft" ? (i + 2) % 3 : event.key === "ArrowRight" ? (i + 1) % 3
        : event.key === "Home" ? 0 : event.key === "End" ? 2 : -1;
      if (next < 0) return;
      event.preventDefault();
      // Manual activation: moving focus must not launch a quota check.
      tabs.forEach((node, j) => { node.tabIndex = j === next ? 0 : -1; });
      tabs[next].focus();
    };
  });

  function update(changed: boolean, finished: boolean) {
    if (changed) {
      models.reset();
      positions.fill(0);
      panel.scrollTop = 0;
    }
    if (!panel.hidden && owner && !owner()) {
      if (index === 0) {
        if (settings.hasAttribute("open")) invalidate();
        else select(0);
      }
      else if (index === 1) select(index);
      else {
        owner = session.selectionGuard();
        if (!changed && !finished) void roles.reload();
      }
    }
    if (changed) roles.reset();
    else if (finished && !roles.panel.hidden) void roles.reload();
  }

  return { panel, update, select, openQuotas: () => select(0, true), hide() { leave(); panel.hidden = true; } };
}
