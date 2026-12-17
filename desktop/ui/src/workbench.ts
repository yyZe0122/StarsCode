import { locale, t } from "./i18n";
import { reveal } from "./motion";
import type { QuotaSnapshot } from "./official-quotas";
import { projectName } from "./navigation";
import { createProfileUsage } from "./profile-usage";
import { createUsageCenter } from "./usage-center";
import { createProfiles, type WatchProfile } from "./profiles";
import type { ThreadSession } from "./session";
import { starIcon } from "./star-icons";
import type { ConnectionState, ProfileScope, ProfileSummary } from "./types";
import { createWorkflowRuns } from "./workflow-runs";
import type { createWorkflowStart } from "./workflow-start";
import { createWorkflows, type WorkflowTab } from "./workflows";
import "./workbench.css";

type Panel = "agent" | "workflow" | "profile" | "usage";

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function createWorkbench(session: ThreadSession, watch: WatchProfile, starts: ReturnType<typeof createWorkflowStart>,
  inspect: (id: string) => void, editProject: () => void, hideDrawer: () => void, snapshot: QuotaSnapshot) {
  const main = document.querySelector("main")!;
  const heading = byId("panel-heading");
  const project = byId("panel-project");
  const badge = byId("agent-pending");
  const catalog = byId<HTMLDialogElement>("catalog");
  const title = byId("catalog-title");
  const profiles = createProfiles(session, watch);
  const workflows = createWorkflows(session, starts, close);
  const usage = createProfileUsage(session, manageProfiles);
  const center = createUsageCenter(session, usage, snapshot);
  const runs = createWorkflowRuns(session, manageWorkflows, starts, inspect);
  const groups = {
    agent: byId("open-agent"), workflow: byId("open-workflows"), profile: byId("open-profiles"), usage: byId("open-usage"),
  };
  const panels = ["agent", "workflow", "profile", "usage"] as const;
  let active: Panel = "agent";
  let connection: ConnectionState | undefined;
  let workspace = "";
  let pending = 0;
  let summaries = session.sessions?.items;
  let drivers = session.root?.taskDrivers;
  let agent = session.currentAgent;
  let turn = session.root?.run_id;

  function expand(panel: Panel, expanded: boolean) {
    if (panel === "usage") return;
    groups[panel].setAttribute("aria-expanded", String(expanded));
    byId(panel + "-links").hidden = !expanded;
  }

  function show(panel: Panel, toggle = false) {
    if (panel === active) {
      if (panel === "usage") center.select(0, true);
      if (panel === "profile" && usage.panel.hidden) center.select(2);
      expand(panel, !toggle || groups[panel].getAttribute("aria-expanded") !== "true");
      return;
    }
    main.querySelectorAll<HTMLElement>(".status-panel:popover-open").forEach(panel => panel.hidePopover());
    if (active === "agent") hideDrawer();
    else if (active === "workflow") runs.hide();
    else center.hide();
    expand(active, false);
    groups[active].removeAttribute("aria-current");
    active = panel;
    updateProject();
    main.dataset.panel = panel;
    groups[active].setAttribute("aria-current", "page");
    expand(active, true);
    heading.hidden = active === "agent";
    if (active === "agent") {
      reveal(byId(byId("thread").hidden ? "compose-stage" : "thread"), "page");
      return;
    }
    heading.querySelector("h2")!.textContent = groups[active === "profile" ? "usage" : active].querySelector("span")!.textContent;
    if (active === "workflow") {
      runs.panel.hidden = false;
      reveal(runs.panel, "page");
      void runs.reload();
    } else {
      center.select(active === "profile" ? 2 : 0, active === "usage");
      reveal(center.panel, "page");
    }
  }

  function chooseProject() {
    show("agent");
    editProject();
  }

  function updateProject() {
    const label = active === "workflow" && starts.targets.globalTarget(workspace)
      ? t("全局", "Global") : projectName(workspace) || t("打开项目", "Open project");
    project.textContent = label;
    project.title = workspace || label;
    project.setAttribute("aria-controls", active === "workflow" ? "workflow-home" : "workspace-form");
    project.setAttribute("aria-label", t("选择项目 · ", "Choose project · ") + project.title);
  }

  function close() {
    if (!catalog.open) return;
    // Let the innermost editor handle dirty drafts, outstanding writes,
    // confirmations and picker dismissal before leaving the directory.
    const editor = catalog.querySelector<HTMLDialogElement>("dialog[open]:not(:has(dialog[open]))");
    if (editor) return editor.requestClose();
    if (active === "workflow") {
      if (!workflows.dismiss()) return;
    } else profiles.dismiss();
    catalog.close();
    if (active === "profile") void usage.reload();
    if (active === "workflow") void runs.enabled.reload();
    if (document.activeElement === document.body) groups[active].focus();
  }

  function manageProfiles(target?: ProfileScope | ProfileSummary) {
    if (catalog.open || byId<HTMLButtonElement>("manage-profiles").disabled) return;
    show("profile");
    title.textContent = t("角色管理", "Manage roles");
    catalog.showModal();
    profiles.open(target);
  }

  function manageWorkflows(tab: WorkflowTab) {
    if (catalog.open || tab === "mine" && byId<HTMLButtonElement>("manage-workflows").disabled) return;
    show("workflow");
    runs.enabled.pause();
    title.textContent = t("模板管理", "Manage templates");
    catalog.showModal();
    workflows.open(tab);
  }

  byId("catalog-close").onclick = event => { if (event.detail <= 1) close(); };
  catalog.oncancel = event => {
    if (event.target !== catalog) return;
    event.preventDefault();
    close();
  };
  catalog.onkeydown = event => {
    if (event.key === "Escape" && (event.isComposing || event.keyCode === 229 || event.repeat)) event.preventDefault();
    if (event.key === "Enter" && event.repeat && event.target instanceof HTMLButtonElement) event.preventDefault();
  };
  project.onclick = event => {
    if (active !== "workflow") return chooseProject();
    runs.enabled.chooseProject(event);
  };
  byId("manage-profiles").onclick = () => manageProfiles();
  byId("manage-workflows").onclick = () => manageWorkflows("mine");
  byId("show-usage").onclick = () => { show("profile"); usage.title.focus(); };
  byId("show-runs").onclick = () => runs.title.focus();
  byId("show-usage").prepend(starIcon("usage"));
  byId("show-runs").prepend(starIcon("activity"));
  byId("manage-workflows").prepend(starIcon("workflow"));
  byId("manage-profiles").prepend(starIcon("star"));
  byId("open-diagnostics").prepend(starIcon("activity"));
  byId("open-settings").prepend(starIcon("settings"));
  for (const kind of panels) {
    const button = groups[kind];
    button.prepend(starIcon(kind === "profile" ? "planet" : kind));
    if (kind !== "usage") button.append(starIcon("chevron"));
    button.onclick = event => { if (event.detail <= 1) show(kind, true); };
    button.onkeydown = event => {
      if (event.isComposing) return;
      const index = panels.indexOf(kind);
      const next = event.key === "ArrowUp" ? (index + panels.length - 1) % panels.length : event.key === "ArrowDown" ? (index + 1) % panels.length
        : event.key === "Home" ? 0 : event.key === "End" ? panels.length - 1 : -1;
      if (next >= 0) groups[panels[next]].focus();
      else if (event.key === "ArrowRight" && kind !== "usage") show(kind);
      else if (event.key === "ArrowLeft") expand(kind, false);
      else if (event.key !== "Enter" || !event.repeat) return;
      event.preventDefault();
    };
  }

  function update(finished: boolean) {
    profiles.update();
    workflows.update();
    const changed = connection !== session.connection || workspace !== session.workspace;
    center.update(changed, finished);
    const count = session.caughtUp ? session.root!.pending.length : 0;
    const refreshRuns = summaries !== session.sessions?.items || drivers !== session.root?.taskDrivers
      || agent !== session.currentAgent || turn !== session.root?.run_id || pending !== count;
    summaries = session.sessions?.items;
    drivers = session.root?.taskDrivers;
    agent = session.currentAgent;
    turn = session.root?.run_id;
    if (pending !== count) {
      pending = count;
      badge.hidden = !count;
      badge.textContent = count ? count.toLocaleString(locale) : "";
      badge.setAttribute("aria-label", t("等你处理 ", "Needs you · ") + count);
    }
    if (!changed) {
      if (refreshRuns && active === "workflow") runs.render();
      return;
    }
    connection = session.connection;
    workspace = session.workspace;
    updateProject();
    runs.reset();
  }

  return { update, show, manageProfiles, follow: runs.follow, agent: () => show("agent"),
    quotas: () => show("usage"),
    focus() { groups[active].focus(); },
    removed() { if (active === "workflow") runs.render(); } };
}
