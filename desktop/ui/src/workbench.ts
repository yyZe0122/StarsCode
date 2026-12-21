import { locale, t } from "./i18n";
import type { QuotaSnapshot } from "./official-quotas";
import { projectName } from "./navigation";
import { createProfileUsage } from "./profile-usage";
import { createUsageCenter } from "./usage-center";
import { createProfiles, type WatchProfile } from "./profiles";
import type { ThreadSession } from "./session";
import type { createSessionActions } from "./session-actions";
import { supportsWorkflowSessions } from "./bridge";
import { iconButton, iconReason, starIcon } from "./star-icons";
import type { ConnectionState, ProfileScope, ProfileSummary } from "./types";
import { createWorkflowRuns } from "./workflow-runs";
import type { createWorkflowStart } from "./workflow-start";
import { createWorkflows } from "./workflows";
import "./workbench.css";

import { createWorkflowHome } from "./workflow-home";

type Panel = "agent" | "workflow" | "usage";
type View = "home" | "console" | "prepare" | "profiles" | "chains";

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function createWorkbench(session: ThreadSession, watch: WatchProfile, starts: ReturnType<typeof createWorkflowStart>,
  inspect: (id: string, workspace?: string) => void, editProject: (event: Event) => Promise<void | null>, panelChanged: (agent: boolean) => void,
  snapshot: QuotaSnapshot, agent: { workspace: string; restore(): void }, actions: ReturnType<typeof createSessionActions>,
  runsLoaded: () => void, workflowFinished: (tree: string) => void) {
  const main = document.querySelector("main")!;
  const heading = byId("panel-heading");
  const project = byId<HTMLButtonElement>("panel-project");
  const home = byId("workflow-home");
  const desk = byId("workflow-desk");
  const catalog = byId("catalog");
  const thread = byId("thread");
  const live = byId("workflow-live");
  const overview = byId("workflow-overview");
  const back = iconButton(byId("stars-back"), "chevron", t("返回当前任务", "Back to current tasks"));
  const create = iconButton(byId("new-workflow"), "plus", t("新建工作流或选择预设", "New workflow or preset"));
  const resume = byId("resume-workflow");
  const runs = createWorkflowRuns(session, runsLoaded, actions.workflowActions, starts.direct.use, workflowFinished);
  starts.onStarted(runs.recordStarted);
  actions.onWorkflowRefresh(() => { if (workflow) runs.reload(); });
  const profiles = createProfiles(session, watch, starts.direct, roleUsage);
  const workflows = createWorkflows(session, starts, () => show("workflow"), runs, id => inspect(id, runs.workspace(id)), {
    edit() { if (view !== "chains") show("workflow", false, undefined, "chains"); },
    closed() { if (active === "workflow" && view === "chains") show("workflow"); },
  });
  const center = createUsageCenter(session, createProfileUsage(session, manageProfiles), snapshot);
  const launcher = createWorkflowHome(session, starts, () => show("workflow", false, undefined, "prepare"));
  const groups = { agent: byId("open-agent"), workflow: byId("open-workflows"),
    usage: iconButton(byId("open-usage"), "usage", t("用量与配额", "Usage & Quotas")) };
  const tabs = { profiles: byId("manage-profiles"), chains: byId("manage-workflows") };
  const navigation = byId("stars-navigation");
  const directories = { profiles: byId("profiles-directory"), chains: byId("workflows-directory") };
  const views = ["chains", "profiles"] as const;
  let expanded = true;
  let active: Panel = "agent";
  let view: View = "home";
  let workflow = false;
  let connection: ConnectionState | undefined;
  let workspace = "";
  let access = false;
  let selected = "";
  let showModels = false;
  let liveModel = "";
  let pending = 0;

  function layout() {
    const inConsole = active === "workflow" && view === "console";
    const running = inConsole && !!session.selectedTree && session.workflowTree;
    home.hidden = active !== "workflow";
    navigation.hidden = home.hidden;
    desk.hidden = home.hidden || view === "chains" || view === "profiles";
    catalog.hidden = home.hidden || !desk.hidden;
    catalog.dataset.view = view;
    live.hidden = !running;
    overview.hidden = desk.hidden || running || view === "prepare";
    back.hidden = home.hidden || !overview.hidden;
    project.hidden = !home.hidden && (!overview.hidden || view === "prepare");
    byId("compose-stage").inert = active !== "agent";
    main.dataset.view = view;
    if (running && thread.parentElement !== byId("workflow-feed")) byId("workflow-feed").append(thread);
    if (!running && thread.parentElement !== main) byId("compose-stage").before(thread);
    launcher.update(!home.hidden && view === "prepare");
    directories.profiles.hidden = view !== "profiles";
    directories.chains.hidden = !expanded || view === "profiles";
    tabs.chains.setAttribute("aria-expanded", String(!directories.chains.hidden));
    tabs.profiles.setAttribute("aria-pressed", String(view === "profiles"));
    resume.hidden = view === "chains" || !workflows.hasEditor;
    const label = projectName(session.workspace) || t("打开项目", "Open project");
    if (project.textContent !== label) project.textContent = label;
    project.title = session.workspace || label;
    project.disabled = !session.supports("core");
    project.setAttribute("aria-label", t("选择项目 · ", "Choose project · ") + project.title);
    create.hidden = !directories.chains.hidden;
    create.disabled = !session.supports("workflows");
    iconReason(create, create.disabled ? t("需要工作流权限", "Workflow access required") : "");
  }

  // Usage and Settings never take ownership of the Agent return location.
  // A direct tree route owns its selection, including the target workspace.
  function show(panel: Panel, route = false, usageTab?: number, next: View = route ? "console" : "home") {
    const change = panel !== "usage" && workflow !== (panel === "workflow");
    const leavingUsage = active === "usage" && panel !== "usage";
    if (panel !== "usage") workflow = panel === "workflow";
    main.querySelectorAll<HTMLElement>(".status-panel:popover-open").forEach(item => item.hidePopover());
    groups[active].removeAttribute("aria-current");
    active = panel;
    main.dataset.panel = panel;
    if (leavingUsage) center.hide();
    groups[active].setAttribute("aria-current", "page");
    heading.hidden = active === "agent";
    if (!heading.hidden) heading.querySelector("h2")!.textContent = active === "usage" ? groups.usage.title : groups.workflow.querySelector("span")!.textContent;
    if (view === "prepare" && (panel !== "workflow" || next !== "prepare")) launcher.clear();
    if (view === "chains" && (panel !== "workflow" || next !== "chains")) workflows.leaveView();
    if (panel === "workflow") {
      view = next;
      if (change) {
        expanded = true;
        runs.enter(agent.workspace);
      }
      else if (next === "home") runs.reload();
      if (!route && session.selectedTree) session.newThread();
    } else if (change && !route) agent.restore();
    layout();
    if (panel === "workflow") {
      if (byId("workflows-panel").hidden) workflows.open(false);
      else if (change) workflows.refresh();
    }
    panelChanged(active === "agent");
    if (panel === "usage") center.select(usageTab, usageTab !== undefined);
  }

  function select(next: View, target?: ProfileScope | ProfileSummary) {
    if (next === "chains") {
      expanded = true;
      if (active !== "workflow" || view === "profiles") show("workflow");
      else layout();
      if (byId("navigation").hidden) byId("expand").click();
      directories.chains.querySelector("input")?.focus();
      return;
    }
    const entering = active !== "workflow" || next !== view;
    show("workflow", false, undefined, next);
    if (next === "profiles") {
      if (target || byId("profiles-panel").hidden) profiles.open(target);
      else if (entering) profiles.refresh();
    }
  }
  function manageProfiles(target?: ProfileScope | ProfileSummary) {
    if (!tabs.profiles.matches(":disabled")) select("profiles", target);
  }
  function roleUsage() {
    show("usage", false, 2);
  }
  project.onclick = event => void editProject(event);
  back.onclick = () => {
    show("workflow");
    byId("tasks-heading").focus();
  };
  create.onclick = () => {
    select("chains");
    directories.chains.querySelector<HTMLButtonElement>(".stars-new")!.click();
  };
  resume.onclick = () => {
    if (!workflows.hasEditor) return;
    show("workflow", false, undefined, "chains");
    workflows.refresh();
  };
  byId("project-refresh").addEventListener("click", () => {
    if (workflow) void runs.reload();
  });
  const badge = byId("settings-badge");
  iconButton(byId("open-settings"), "settings", t("设置", "Settings")).append(badge);
  for (const kind of ["agent", "workflow", "usage"] as const) {
    const button = groups[kind];
    if (kind !== "usage") button.prepend(starIcon(kind));
    button.onclick = () => show(kind);
    button.onkeydown = event => {
      if (kind === "usage" || event.isComposing) return;
      if (!["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
      event.preventDefault();
      (event.key === "Home" || event.key !== "End" && kind === "workflow" ? groups.agent : groups.workflow).focus();
    };
  }
  tabs.chains.prepend(starIcon("chevron"));
  tabs.chains.onclick = () => {
    if (directories.chains.hidden) {
      select("chains");
      if (!workflows.hasEditor) workflows.refresh();
    } else {
      expanded = false;
      layout();
    }
  };
  tabs.profiles.onclick = () => select("profiles");
  for (const [i, key] of views.entries()) {
    const button = tabs[key];
    button.onkeydown = event => {
      if (event.isComposing) return;
      const index = event.key === "ArrowLeft" || event.key === "ArrowRight" ? 1 - i
        : event.key === "Home" ? 0 : event.key === "End" ? 1 : -1;
      if (index === -1) return;
      event.preventDefault();
      const next = views[index];
      if (!tabs[next].matches(":disabled")) { select(next); tabs[next].focus(); }
    };
  }

  function update(finished: boolean, event?: string) {
    profiles.update();
    workflows.update();
    const changed = connection !== session.connection || workspace !== session.workspace;
    center.update(changed, finished);
    const count = session.caughtUp ? session.root!.pending.length : 0;
    const allowed = session.connection.status === "connected" && supportsWorkflowSessions(session.connection.negotiated);
    const reconnect = connection !== session.connection || access !== allowed;
    const switched = selected !== session.selectedTree;
    const modelsChanged = showModels !== session.showSessionModels;
    showModels = session.showSessionModels;
    const currentModel = showModels && session.caughtUp ? session.root!.selection.model : "";
    const bindingChanged = currentModel !== liveModel;
    liveModel = currentModel;
    const refresh = !switched && (pending !== count || finished || event === "run.started" || event?.startsWith("root."));
    access = allowed;
    selected = session.selectedTree;
    pending = count;
    const badge = byId("agent-pending");
    if (!workflow || reconnect) {
      badge.hidden = !count || workflow;
      badge.textContent = count ? count.toLocaleString(locale) : "";
      badge.setAttribute("aria-label", t("待处理 ", "Pending · ") + count);
    }
    connection = session.connection;
    workspace = session.workspace;
    layout();
    if (reconnect) runs.reset();
    else if (workflow) {
      if (switched || modelsChanged || bindingChanged) runs.render();
      if (count && session.workflowTree) runs.waiting(session.selectedTree, session.root!.head_seq);
      if (session.workflowTree && refresh || modelsChanged && showModels) runs.reload();
      if (!live.hidden && session.caughtUp && document.visibilityState !== "hidden") runs.viewed(session.root!);
    }
  }
  return { update, show, select, manageProfiles, roleUsage,
    follow: runs.follow, reference: runs.reference, summary: runs.summary, conversations: runs.conversations,
    get workflow() { return workflow; },
    agent: () => show("agent"),
    quotas() { show("usage", false, 0); },
    focus() { (active === "workflow" && (view === "chains" || view === "profiles") ? tabs[view] : groups[active]).focus(); },
    removed() { if (workflow) void runs.reload(); } };
}
