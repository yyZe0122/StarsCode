import { locale, t } from "./i18n";
import { projectName } from "./navigation";
import { resizeConversation } from "./output";
import type { ThreadSession } from "./session";
import { iconButton } from "./star-icons";
import type { RootHistoryRecord } from "./types";
import { showState } from "./tree";
import { element } from "./turn";
import { createWorkspaceDiff } from "./workspace-diff";

type PendingState = "empty" | "folded" | "open";

export function createInspector(session: ThreadSession, leaveHistory: () => void) {
  const drawer = document.getElementById("drawer")!;
  const back = iconButton(document.querySelector("#drawer-back")!, "back", t("返回概览", "Back to overview"));
  const overview = document.getElementById("status-card")!;
  const summary = document.getElementById("workspace-status")!;
  const main = document.querySelector("main")!;
  const dismiss = document.getElementById("close-inspector")!;
  const wide = matchMedia("(min-width: 68rem)");
  const panel = document.getElementById("diff-panel")!;
  const diff = createWorkspaceDiff(session);
  const past = element("section", "", "turn-inspector");
  past.tabIndex = -1;
  past.id = "turn-inspector";
  past.hidden = true;
  drawer.append(past);
  const subtasks = document.getElementById("subtask-summary")!;
  const card = document.querySelector<HTMLDetailsElement>("#task-card")!;
  const inspector = document.getElementById("inspector")!;
  const tree = document.getElementById("tasks")!;
  const title = inspector.querySelector("h2")!;
  const heading = document.getElementById("drawer-title")!;
  const pending = document.getElementById("pending-view")!;
  const banner = document.getElementById("pending")!;
  const trigger = document.getElementById("inspect-pending")!;
  const tools = document.getElementById("turn-tools")!;
  let pendingState: PendingState = "empty";
  function copyTurnId(code: HTMLElement) {
    const label = t("复制轮次 ID", "Copy turn ID");
    const copy = iconButton(element("button", "", "quiet icon copy-turn-id"), "copy", label);
    copy.type = "button";
    copy.onclick = async () => {
      const id = code.textContent!;
      try {
        await navigator.clipboard.writeText(id);
        iconButton(copy, "check", t("已复制", "Copied"));
        window.setTimeout(() => iconButton(copy, "copy", label), 1400);
      } catch {
        if (!code.isConnected || id !== code.textContent) return;
        code.focus();
        window.getSelection()?.selectAllChildren(code);
      }
    };
    code.after(copy);
  }
  copyTurnId(document.getElementById("run-id")!);
  let overviewTop = 0;
  let returnTo: HTMLElement | undefined;
  let project = "";
  let previousPanel = main.dataset.panel;
  let selected = "";
  let treeTop = 0;
  let sameSession: (() => boolean) | undefined;
  let active: { view: HTMLElement; origin: HTMLElement; release: () => void; generation: number } | undefined;

  // Task history owns the current title and the tree's return position.
  new MutationObserver(() => {
    if (active?.view === card) heading.textContent = title.textContent;
  }).observe(title, { childList: true });
  card.querySelector("summary")!.onfocus = () => inspector.focus({ preventScroll: true });

  function rememberTree() {
    if (!inspector.classList.contains("reading-history")) treeTop = inspector.scrollTop;
  }
  tree.addEventListener("click", rememberTree, true);
  tree.addEventListener("focusin", event => {
    const row = (event.target as Element).closest(".task");
    if (row) selected = row.querySelector<HTMLButtonElement>(".task-history-open")!.dataset.taskId!;
  });

  const available = () => !!session.workspace && (main.dataset.panel === "agent"
    || main.dataset.panel === "workflow" && main.dataset.view === "console");
  drawer.classList.toggle("docked", wide.matches);
  wide.onchange = () => {
    const focused = drawer.contains(document.activeElement);
    changeView(() => {
      drawer.classList.toggle("docked", wide.matches);
      if (!active) displayOverview(wide.matches);
    });
    if (focused && drawer.hidden) summary.focus({ preventScroll: true });
    else if (wide.matches && document.activeElement === dismiss) back.focus({ preventScroll: true });
  };

  function expanded(view: HTMLElement, open: boolean, origin?: HTMLElement) {
    document.querySelectorAll('[aria-controls="' + view.id + '"]').forEach(trigger => {
      trigger.setAttribute("aria-expanded", String(open && (view !== panel || trigger === origin)));
    });
  }

  function release() {
    if (!active) return;
    const { view, release: cleanup } = active;
    if (view === card) rememberTree();
    active = undefined;
    expanded(view, false);
    cleanup();
    view.hidden = true;
  }

  function changeView(change: () => void) {
    resizeConversation(() => {
      change();
      // A floating drawer can cover the entire chat column. Move the same
      // counter into its header and change both rows under one scroll anchor.
      const floating = !drawer.hidden && !wide.matches;
      if (floating !== drawer.contains(banner)) {
        if (floating) dismiss.before(banner);
        else tools.prepend(banner);
      }
      pending.hidden = pendingState !== "open" || floating;
      banner.hidden = pendingState === "empty" || !pending.hidden;
      trigger.setAttribute("aria-expanded", String(!pending.hidden));
    });
  }

  function setPending(state: PendingState) {
    if (state !== pendingState) changeView(() => { pendingState = state; });
  }

  function displayOverview(open: boolean) {
    if (!overview.hidden) overviewTop = overview.scrollTop;
    drawer.hidden = overview.hidden = !open || !available();
    drawer.classList.remove("detail");
    heading.textContent = t("概览", "Overview");
    back.hidden = true;
    summary.setAttribute("aria-expanded", String(!drawer.hidden));
    if (!drawer.hidden) overview.scrollTop = overviewTop;
  }

  function hide(restore = drawer.contains(document.activeElement), open = wide.matches) {
    const origin = active?.origin;
    changeView(() => {
      release();
      displayOverview(open);
    });
    if (restore) {
      const focusOrigin = !wide.matches && !drawer.hidden && !overview.contains(origin ?? null) ? overview : origin;
      const target = [focusOrigin, overview, returnTo, summary, document.getElementById("retry")!, document.getElementById("connection")!, document.getElementById("open-agent")!]
        .find(item => item && item.getClientRects().length && !item.matches(":disabled"));
      target?.focus({ preventScroll: true });
    }
    if (drawer.hidden || wide.matches) returnTo = undefined;
  }

  function showOverview() {
    if (!available()) return;
    hide(false, true);
    overview.focus({ preventScroll: true });
  }

  function show(view: HTMLElement, origin: HTMLElement, title: string, cleanup: () => void) {
    changeView(() => {
      if (!overview.hidden) overviewTop = overview.scrollTop;
      release();
      if (!wide.matches && !overview.contains(origin)) returnTo = origin;
      overview.hidden = true;
      summary.setAttribute("aria-expanded", "false");
      back.hidden = false;
      drawer.classList.add("detail");
      active = { view, origin, release: cleanup, generation: session.generation };
      heading.textContent = title;
      drawer.hidden = view.hidden = false;
      expanded(view, true, origin);
    });
  }
  back.onclick = () => hide(true, true);
  summary.onclick = () => !overview.hidden ? hide(true) : showOverview();
  dismiss.onclick = () => hide(true);
  trigger.addEventListener("click", event => {
    if (drawer.hidden || wide.matches) return;
    // The floating drawer only obscures the pending panel. If it was
    // already open, reveal it without toggling the user's collapsed state.
    hide(false);
    if (!pending.hidden) {
      event.stopImmediatePropagation();
      pending.focus({ preventScroll: true });
    }
  }, true);
  drawer.onkeydown = event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229
      || (event.target as Element).closest("dialog, :popover-open")) return;
    event.preventDefault();
    if (event.repeat) return;
    const fold = (event.target as Element).closest("details[open]");
    if (fold && fold !== card) {
      fold.removeAttribute("open");
      fold.querySelector("summary")!.focus({ preventScroll: true });
    } else if (active?.view === card && inspector.classList.contains("reading-history")) leaveHistory();
    else if (active) hide(true, wide.matches || !pending.contains(active.origin));
    else if (!wide.matches) hide(true);
  };

  function update() {
    const { connection, generation, selectedTree, workspace } = session;
    if (!sameSession?.()) {
      sameSession = () => connection === session.connection && generation === session.generation
        && selectedTree === session.selectedTree && workspace === session.workspace;
      selected = "";
      returnTo = undefined;
      treeTop = 0;
      inspector.scrollTop = 0;
      diff.forget();
    }
    if (project !== workspace) {
      project = workspace;
      overviewTop = overview.scrollTop = 0;
      if (!wide.matches && !drawer.hidden) hide(false);
    }
    const changedPanel = previousPanel !== main.dataset.panel;
    previousPanel = main.dataset.panel;
    if (!available()) {
      if (!drawer.hidden) hide(false, false);
      return;
    }
    if (!active) {
      if (wide.matches && drawer.hidden && main.dataset.panel === "agent") hide(false);
      if (changedPanel && main.dataset.panel === "workflow" && !drawer.hidden && wide.matches) hide(false, false);
      return;
    }
    if (active.generation !== session.generation || active.view === panel && !diff.current()
      || active.view === card && !session.root) hide();
  }

  function openChanges(trigger: HTMLElement, repository = session.workspace, baseline = false) {
    if (!diff.available(baseline) || !trigger.isConnected) return;
    const label = baseline ? session.workspaceProject?.branch + t(" · 基线 Diff", " · Baseline diff")
      : projectName(repository) + t(" · 只读 Diff", " · Read-only diff");
    show(panel, trigger, label, diff.clear);
    diff.open(repository, baseline);
    document.getElementById("diff-view")!.focus({ preventScroll: true });
  }

  function reviewButton() {
    if (!diff.available()) return;
    const button = element("button", t("查看项目改动", "Review project changes"), "interaction-diff");
    button.type = "button";
    button.setAttribute("aria-controls", panel.id);
    button.setAttribute("aria-expanded", String(diff.current(session.workspace)));
    // Approval summaries are untrusted text. Only the workspace is known.
    button.onclick = () => openChanges(button);
    return button;
  }

  function showTree(origin: HTMLElement) {
    show(card, origin, t("任务树", "Task tree"), () => {
      card.open = false;
      leaveHistory();
    });
    card.open = true;
    const task = selected && Array.from(tree.querySelectorAll<HTMLButtonElement>(".task-history-open"))
      .find(button => button.dataset.taskId === selected)?.closest(".task");
    if (selected && !task) {
      selected = "";
      treeTop = 0;
    }
    const label = task && task.querySelector("summary");
    inspector.scrollTop = treeTop;
    (label && label.getClientRects().length ? label : inspector).focus({ preventScroll: true });
  }
  function showTurn(origin: HTMLElement) {
    showTree(origin);
    const binding = document.querySelector<HTMLDetailsElement>("#binding")!;
    binding.open = true;
    inspector.scrollTop = 0;
    binding.querySelector("summary")!.focus({ preventScroll: true });
  }

  function showPast(origin: HTMLElement, run: string, rows: RootHistoryRecord[], read?: () => void) {
    const title = t("历史轮次 · 只读", "Past turn · Read only");
    show(past, origin, title, () => past.replaceChildren());
    const fields = element("dl", "", "fields");
    function entry(label: string, value: string) {
      const data = element("dd");
      const code = element("code", value);
      code.tabIndex = 0;
      data.append(code);
      fields.append(element("dt", label), data);
      return code;
    }
    entry(t("树 ID", "Tree ID"), session.selectedTree);
    copyTurnId(entry(t("轮次 ID", "Turn ID"), run));
    for (const row of rows) {
      if (row.type === "run.started") entry(t("开始", "Started"), new Date(row.at).toLocaleString(locale));
      if (row.type === "run.finished") {
        entry(t("结束", "Finished"), new Date(row.at).toLocaleString(locale));
        const result = element("span");
        showState(result, row.state!);
        entry(t("结果", "Result"), result.textContent!);
      }
    }
    past.append(fields, element("p", t("仅显示已加载的记录。任务树与操作仍属于当前轮。",
      "Only loaded records are shown. Tasks and actions apply to the current turn.")));
    if (read) {
      const action = element("button", t("阅读此轮", "Read this turn"));
      action.onclick = () => { hide(false); read(); };
      past.append(action);
    }
    past.focus({ preventScroll: true });
  }
  function showFailure(origin: HTMLElement) {
    showTree(origin);
    const failed = card.querySelector<HTMLElement>("#tasks ul .task > .state[data-state=failed]");
    if (!failed) return;
    for (let list = failed.closest("ul"); list && list.id !== "tasks"; list = list.parentElement!.closest("ul")) {
      list.hidden = false;
      list.parentElement!.querySelector(":scope > .task > .branch")!.setAttribute("aria-expanded", "true");
    }
    failed.focus({ preventScroll: true });
    failed.closest(".task")!.scrollIntoView({ block: "nearest" });
  }
  subtasks.onclick = () => showFailure(subtasks);
  card.ontoggle = () => { if (!card.open && active?.view === card) hide(); };
  card.addEventListener("focusin", event => {
    const target = event.target;
    if (target instanceof HTMLElement && target.matches("code[tabindex]")) window.getSelection()?.selectAllChildren(target);
  });
  return { update, available, setPending, reviewButton, show, hide, showOverview, openChanges, showTree, showFailure, showTurn, showPast };
}
