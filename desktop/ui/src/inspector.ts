import { locale, t } from "./i18n";
import { resizeConversation } from "./output";
import type { ThreadSession } from "./session";
import type { RootHistoryRecord } from "./types";
import { showState } from "./tree";
import { element } from "./turn";
import { createWorkspaceDiff } from "./workspace-diff";

export function createInspector(session: ThreadSession, leaveHistory: () => void) {
  const drawer = document.getElementById("drawer")!;
  const pin = document.getElementById("drawer-pin")!;
  const dismiss = document.getElementById("close-inspector")!;
  const wide = matchMedia("(min-width: 70rem)");
  const panel = document.getElementById("diff-panel")!;
  const changes = document.getElementById("inspect-diff")!;
  const diff = createWorkspaceDiff(session);
  const past = element("section", "", "turn-inspector");
  past.tabIndex = -1;
  past.id = "turn-inspector";
  past.hidden = true;
  drawer.append(past);
  const tasks = document.getElementById("inspect")!;
  const subtasks = document.getElementById("subtask-summary")!;
  const card = document.querySelector<HTMLDetailsElement>("#task-card")!;
  const summary = card.querySelector("summary")!;
  let active: { view: HTMLElement; origin: HTMLElement; release: () => void; generation: number } | undefined;

  function dock(pinned: boolean) {
    resizeConversation(() => {
      drawer.classList.toggle("docked", pinned);
      pin.setAttribute("aria-pressed", String(pinned));
    });
  }
  pin.onclick = () => dock(wide.matches && !drawer.classList.contains("docked"));
  wide.onchange = () => {
    if (!wide.matches) {
      if (document.activeElement === pin) dismiss.focus({ preventScroll: true });
      if (drawer.classList.contains("docked")) dock(false);
    }
  };

  function expanded(view: HTMLElement, open: boolean) {
    document.querySelectorAll('[aria-controls="' + view.id + '"]').forEach(trigger => {
      trigger.setAttribute("aria-expanded", String(open));
    });
  }

  function release() {
    if (!active) return;
    const { view, release: cleanup } = active;
    active = undefined;
    expanded(view, false);
    view.hidden = true;
    cleanup();
  }

  function changeView(change: () => void) {
    if (drawer.classList.contains("docked")) resizeConversation(change);
    else change();
  }

  function hide(restore = drawer.contains(document.activeElement)) {
    if (!active) return;
    const { origin } = active;
    changeView(() => {
      release();
      drawer.hidden = true;
    });
    if (restore) {
      const target = [origin, changes, tasks, document.getElementById("retry")!, document.getElementById("connection")!, document.getElementById("open-agent")!]
        .find(item => item.getClientRects().length && !item.matches(":disabled"));
      target?.focus({ preventScroll: true });
    }
  }

  function show(view: HTMLElement, origin: HTMLElement, title: string, cleanup: () => void) {
    changeView(() => {
      release();
      active = { view, origin, release: cleanup, generation: session.generation };
      document.getElementById("drawer-title")!.textContent = title;
      drawer.hidden = view.hidden = false;
      expanded(view, true);
    });
  }
  dismiss.onclick = () => hide(true);
  drawer.onkeydown = event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229
      || (event.target as Element).closest("dialog, :popover-open")) return;
    event.preventDefault();
    if (event.repeat) return;
    const fold = (event.target as Element).closest("details[open]");
    if (fold && fold !== card) {
      fold.removeAttribute("open");
      fold.querySelector("summary")!.focus({ preventScroll: true });
    } else if (document.getElementById("task-history")?.contains(event.target as Node)) leaveHistory();
    else hide(true);
  };

  function update() {
    changes.hidden = !diff.available();
    if (!active) return;
    if (active.generation !== session.generation || active.view === panel && !diff.current()
      || active.view === card && !session.root) hide();
  }

  function openChanges(trigger: HTMLElement) {
    if (!diff.available() || !trigger.isConnected) return;
    show(panel, trigger, t("项目改动", "Project changes"), diff.clear);
    diff.open();
    document.getElementById("diff-view")!.focus({ preventScroll: true });
  }

  function reviewButton() {
    if (!diff.available()) return;
    const button = element("button", t("查看项目改动", "Review project changes"), "interaction-diff");
    button.type = "button";
    button.setAttribute("aria-controls", panel.id);
    button.setAttribute("aria-expanded", String(active?.view === panel));
    // Approval summaries are untrusted text. Only the workspace is known.
    button.onclick = () => openChanges(button);
    return button;
  }

  changes.onclick = () => active?.view === panel ? hide(true) : openChanges(changes);
  function showTree(origin: HTMLElement) {
    show(card, origin, t("任务树", "Task tree"), () => {
      card.open = false;
      leaveHistory();
    });
    card.open = true;
    card.scrollTop = 0;
    summary.focus({ preventScroll: true });
  }
  function showTurn(origin: HTMLElement) {
    showTree(origin);
    const binding = document.querySelector<HTMLDetailsElement>("#binding")!;
    binding.open = true;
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
    }
    entry(t("树 ID", "Tree ID"), session.selectedTree);
    entry(t("轮次 ID", "Turn ID"), run);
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
  tasks.onclick = () => active?.view === card ? hide(true) : showTree(tasks);
  subtasks.onclick = () => {
    showTree(subtasks);
    const failed = card.querySelector<HTMLElement>("#tasks ul .task > .state[data-state=failed]");
    if (!failed) return;
    for (let list = failed.closest("ul"); list && list.id !== "tasks"; list = list.parentElement!.closest("ul")) {
      list.hidden = false;
      list.parentElement!.querySelector(":scope > .task > .branch")!.setAttribute("aria-expanded", "true");
    }
    failed.focus({ preventScroll: true });
    failed.closest(".task")!.scrollIntoView({ block: "nearest" });
  };
  card.ontoggle = () => { if (!card.open && active?.view === card) hide(); };
  card.addEventListener("focusin", event => {
    const target = event.target;
    if (target instanceof HTMLElement && target.matches("code[tabindex]")) window.getSelection()?.selectAllChildren(target);
  });
  return { update, reviewButton, show, hide, openChanges, showTree, showTurn, showPast };
}
