import type { ThreadSession } from "./session";
import { createWorkspaceDiff } from "./workspace-diff";

// Side panels can stay beside the editor, but need a modal drawer when narrow.
export function bindDrawer(panel: HTMLDialogElement, hide: () => void, dismiss: () => void) {
  const drawer = matchMedia("(width < 70rem)");
  function show() {
    if (drawer.matches) panel.showModal();
    else panel.show();
  }

  panel.oncancel = event => {
    event.preventDefault();
    dismiss();
  };
  panel.onkeydown = event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.isComposing) return;
    event.preventDefault();
    if (!event.repeat) dismiss();
  };

  // Changing modality requires reopening the same dialog. Wait for nested
  // previews and confirmations first, and never cover a focused editor.
  function resize() {
    if (!panel.open || document.querySelector("dialog:modal:not(#task-panel, #workflow-progress)")) return;
    const modal = panel.matches(":modal");
    if (modal && document.activeElement === document.body) panel.querySelector<HTMLButtonElement>("header button.icon")!.focus();
    if (modal === drawer.matches) return;
    const focused = document.activeElement;
    if (!(focused instanceof HTMLElement) || !panel.contains(focused)) return hide();
    panel.close();
    show();
    focused.focus({ preventScroll: true });
  }
  drawer.onchange = resize;
  document.addEventListener("close", resize, true);
  return show;
}

export function createInspector(session: ThreadSession, closeProgress: () => void) {
  const panel = document.querySelector<HTMLDialogElement>("#task-panel")!;
  const show = bindDrawer(panel, hide, close);
  const tasks = document.getElementById("inspect")!;
  const pending = document.getElementById("inspect-pending")!;
  const changes = document.getElementById("inspect-diff")!;
  const diff = createWorkspaceDiff(session);
  const tabs = document.getElementById("inspector-tabs")!;
  const taskTab = document.getElementById("tasks-tab")!;
  const pendingTab = document.getElementById("pending-tab")!;
  const diffTab = document.getElementById("diff-tab")!;
  const entries = [[taskTab, tasks], [pendingTab, pending], [diffTab, changes]];
  let active: HTMLElement | undefined;
  let origin = tasks;

  function select(tab: HTMLElement) {
    if (tab.hidden || active === tab) return;
    active = tab;
    for (const [item, trigger] of entries) {
      const selected = item === tab;
      trigger.setAttribute("aria-expanded", String(selected));
      item.setAttribute("aria-selected", String(selected));
      item.tabIndex = selected ? 0 : -1;
      document.getElementById(item.getAttribute("aria-controls")!)!.hidden = !selected;
    }
    document.getElementById("binding")!.hidden = tab === diffTab;
    if (tab === diffTab) diff.open();
    else diff.clear();
  }

  function open(tab: HTMLElement, from: HTMLElement) {
    if (tab.hidden) return;
    origin = from;
    select(tab);
    if (!panel.open) show();
    tab.focus({ preventScroll: true });
  }

  function hide() {
    active = undefined;
    diff.clear();
    panel.close();
    for (const [, trigger] of entries) trigger.setAttribute("aria-expanded", "false");
  }

  function close() {
    hide();
    const target = [origin, tasks, changes, document.getElementById("retry")!, document.getElementById("connection")!]
      .find(trigger => !trigger.closest("[hidden]") && !trigger.matches(":disabled"));
    target?.focus();
  }

  function update() {
    const focused = panel.contains(document.activeElement);
    taskTab.hidden = pendingTab.hidden = !session.root;
    changes.hidden = diffTab.hidden = !diff.available();
    if (active && (active.hidden || active === diffTab && !diff.current())) {
      if (focused) close();
      else hide();
    }
  }

  function toggle(tab: HTMLElement, from: HTMLElement) {
    if (panel.open && active === tab) {
      hide();
      from.focus();
    } else {
      closeProgress();
      open(tab, from);
    }
  }

  for (const [tab, trigger] of entries) {
    trigger.onclick = () => toggle(tab, trigger);
    tab.onclick = () => select(tab);
  }
  tabs.onkeydown = event => {
    if (event.isComposing || !active) return;
    const visible = entries.map(([item]) => item).filter(item => !item.hidden);
    const index = visible.indexOf(active);
    const tab = event.key === "Home" ? visible[0] : event.key === "End" ? visible.at(-1)
      : event.key === "ArrowLeft" ? visible.at(index - 1)
      : event.key === "ArrowRight" ? visible[(index + 1) % visible.length] : undefined;
    if (!tab) return;
    event.preventDefault();
    select(tab);
    tab.focus();
  };
  document.getElementById("close-inspector")!.onclick = close;
  panel.addEventListener("close", () => { if (!panel.open && active) close(); });
  panel.addEventListener("focusin", event => {
    const target = event.target;
    if (target instanceof HTMLElement && target.matches("code[tabindex]")) window.getSelection()?.selectAllChildren(target);
  });
  return { update, hide, openPending: (from: HTMLElement) => open(pendingTab, from) };
}
