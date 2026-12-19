import { locale, t } from "./i18n";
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

import { createWorkflowHome } from "./workflow-home";

type Panel = "agent" | "workflow" | "usage";
type View = "console" | "profiles" | "chains";

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function createWorkbench(session: ThreadSession, watch: WatchProfile, starts: ReturnType<typeof createWorkflowStart>,
  inspect: (id: string) => void, editProject: (event: Event) => Promise<void | null>, panelChanged: (agent: boolean) => void,
  snapshot: QuotaSnapshot, restore: (workflow: boolean) => void, newTask: () => void, runsLoaded: () => void) {
  const main = document.querySelector("main")!;
  const heading = byId("panel-heading");
  const project = byId<HTMLButtonElement>("panel-project");
  const home = byId("workflow-home");
  const desk = byId("workflow-desk");
  const catalog = byId("catalog");
  const thread = byId("thread");
  const live = byId("workflow-live");
  const profiles = createProfiles(session, watch);
  const workflows = createWorkflows(session, starts, () => select("console"));
  const center = createUsageCenter(session, createProfileUsage(session, manageProfiles), snapshot);
  const runs = createWorkflowRuns(session, inspect, runsLoaded);
  const launcher = createWorkflowHome(session, starts, newTask);
  const groups = { agent: byId("open-agent"), workflow: byId("open-workflows"), usage: byId("open-usage") };
  const tabs = { console: byId("show-runs"), profiles: byId("manage-profiles"), chains: byId("manage-workflows") };
  const views: View[] = ["console", "profiles", "chains"];
  let active: Panel = "agent";
  let view: View = "console";
  let workflow = false;
  let connection: ConnectionState | undefined;
  let workspace = "";
  let summaries = session.sessions?.items;
  let selected = "";
  let pending = 0;

  function layout() {
    const inConsole = active === "workflow" && view === "console";
    const running = inConsole && !!session.selectedTree && session.workflowTree;
    home.hidden = active !== "workflow";
    desk.hidden = !inConsole;
    catalog.hidden = home.hidden || inConsole;
    catalog.dataset.view = view;
    live.hidden = !running;
    main.dataset.view = view;
    if (running && thread.parentElement !== byId("workflow-feed")) byId("workflow-feed").append(thread);
    if (!running && thread.parentElement !== main) byId("compose-stage").before(thread);
    launcher.update(inConsole);
    for (const key of views) {
      tabs[key].setAttribute("aria-selected", String(key === view));
      tabs[key].tabIndex = key === view ? 0 : -1;
    }
    const label = projectName(session.workspace) || t("打开项目", "Open project");
    if (project.textContent !== label) project.textContent = label;
    project.title = session.workspace || label;
    project.disabled = !session.supports("core");
    project.setAttribute("aria-label", t("选择项目 · ", "Choose project · ") + project.title);
    byId<HTMLButtonElement>("new-workflow").disabled = !session.allows("workflow_start") || session.worktreeCleaned;
  }

  // A tree route already owns the selection. Only an explicit panel switch
  // restores the other panel's last tree for this project.
  function show(panel: Panel, route = false, usageTab?: number) {
    const change = panel !== "usage" && workflow !== (panel === "workflow");
    if (active === "usage" && panel !== "usage") center.hide();
    if (panel !== "usage") workflow = panel === "workflow";
    main.querySelectorAll<HTMLElement>(".status-panel:popover-open").forEach(item => item.hidePopover());
    groups[active].removeAttribute("aria-current");
    active = panel;
    main.dataset.panel = panel;
    groups[active].setAttribute("aria-current", "page");
    heading.hidden = active === "agent";
    if (!heading.hidden) heading.querySelector("h2")!.textContent = groups[active].querySelector("span")!.textContent;
    if (panel === "workflow") view = "console";
    if (change && !route) restore(workflow);
    layout();
    panelChanged(active === "agent");
    if (active === "workflow") void runs.reload();
    if (panel === "usage") center.select(usageTab, usageTab !== undefined);
  }

  function select(next: View, target?: ProfileScope | ProfileSummary, tab?: WorkflowTab) {
    if (active !== "workflow") show("workflow");
    view = next;
    layout();
    if (next === "profiles" && (target || byId("profiles-panel").hidden)) profiles.open(target);
    if (next === "chains") {
      if (byId("workflows-panel").hidden) workflows.open(tab);
      else workflows.resumePresets();
    }
    panelChanged(false);
  }
  function manageProfiles(target?: ProfileScope | ProfileSummary) {
    if (!tabs.profiles.matches(":disabled")) select("profiles", target);
  }
  function roleUsage() {
    show("usage", false, 2);
  }
  project.onclick = event => void editProject(event);
  byId("new-workflow").onclick = newTask;
  byId("project-refresh").addEventListener("click", () => {
    if (workflow) void runs.reload();
  });
  byId("show-usage").onclick = roleUsage;
  byId("show-usage").prepend(starIcon("usage"));
  byId("open-diagnostics").prepend(starIcon("activity"));
  byId("open-settings").prepend(starIcon("settings"));
  for (const kind of ["agent", "workflow", "usage"] as const) {
    const button = groups[kind];
    button.prepend(starIcon(kind));
    button.onclick = () => show(kind);
    button.onkeydown = event => {
      if (kind === "usage" || event.isComposing) return;
      if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
      event.preventDefault();
      (event.key === "Home" || event.key !== "End" && kind === "workflow" ? groups.agent : groups.workflow).focus();
    };
  }
  for (const [i, key] of views.entries()) {
    const button = tabs[key];
    button.prepend(starIcon(key === "console" ? "activity" : key === "profiles" ? "planet" : "workflow"));
    button.onclick = () => select(key);
    button.onkeydown = event => {
      if (event.isComposing) return;
      const index = event.key === "ArrowLeft" ? (i + 2) % 3 : event.key === "ArrowRight" ? (i + 1) % 3
        : event.key === "Home" ? 0 : event.key === "End" ? 2 : -1;
      if (index === -1) return;
      event.preventDefault();
      const next = tabs[views[index]];
      if (!next.matches(":disabled")) { next.click(); next.focus(); }
    };
  }

  function update(finished: boolean) {
    profiles.update();
    workflows.update();
    const changed = connection !== session.connection || workspace !== session.workspace;
    center.update(changed, finished);
    const count = session.caughtUp ? session.root!.pending.length : 0;
    const refreshRuns = summaries !== session.sessions?.items || selected !== session.selectedTree || pending !== count || finished;
    summaries = session.sessions?.items;
    selected = session.selectedTree;
    pending = count;
    if (changed) {
      byId("agent-pending").hidden = true;
      byId("workflow-pending").hidden = true;
    }
    const badge = byId((selected ? session.workflowTree : workflow) ? "workflow-pending" : "agent-pending");
    badge.hidden = !count;
    badge.textContent = count ? count.toLocaleString(locale) : "";
    badge.setAttribute("aria-label", t("等你处理 ", "Needs you · ") + count);
    connection = session.connection;
    workspace = session.workspace;
    layout();
    if (changed) runs.reset();
    else if (workflow && refreshRuns) {
      if (selected && session.workflowTree && !runs.reference(selected) && !session.loading) void runs.reload();
      else runs.render();
    }
  }
  return { update, show, select, newTask, manageProfiles, roleUsage, follow: runs.follow, reference: runs.reference,
    get workflow() { return workflow; },
    agent: () => show("agent"),
    quotas() { show("usage", false, 0); },
    focus() { groups[active].focus(); },
    removed() { if (workflow) void runs.reload(); } };
}
