import type { ThreadSession } from "./session";
import { createWorkspaceDiff } from "./workspace-diff";

// Only the read-only project diff uses a side panel.
function bindDrawer(panel: HTMLDialogElement, hide: () => void, dismiss: () => void) {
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
    if (!panel.open || document.querySelector("dialog:modal:not(#diff-panel)")) return;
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

export function createInspector(session: ThreadSession) {
  const panel = document.querySelector<HTMLDialogElement>("#diff-panel")!;
  const changes = document.getElementById("inspect-diff")!;
  const diff = createWorkspaceDiff(session);
  const show = bindDrawer(panel, hide, close);
  const tasks = document.getElementById("inspect")!;
  const card = document.querySelector<HTMLDetailsElement>("#task-card")!;
  const summary = card.querySelector("summary")!;
  let generation = -1;

  function hide() {
    diff.clear();
    panel.close();
    changes.setAttribute("aria-expanded", "false");
  }

  function close() {
    hide();
    const target = [changes, tasks, document.getElementById("retry")!, document.getElementById("connection")!]
      .find(trigger => !trigger.closest("[hidden]") && !trigger.matches(":disabled"));
    target?.focus();
  }

  function update() {
    changes.hidden = !diff.available();
    if (panel.open && (changes.hidden || !diff.current())) {
      if (panel.contains(document.activeElement)) close();
      else hide();
    }
    if (generation !== session.generation) {
      generation = session.generation;
      card.open = false;
    }
    card.hidden = !session.root || (!card.open && session.root.tree_state.length <= 1);
  }

  changes.onclick = () => {
    if (panel.open) return close();
    changes.setAttribute("aria-expanded", "true");
    show();
    diff.open();
    document.getElementById("diff-view")!.focus({ preventScroll: true });
  };
  document.getElementById("close-inspector")!.onclick = close;
  tasks.onclick = () => {
    card.hidden = false;
    card.open = true;
    summary.focus({ preventScroll: true });
    card.scrollIntoView({ block: "start" });
  };
  card.ontoggle = () => {
    tasks.setAttribute("aria-expanded", String(card.open));
    if (!card.open && (session.root?.tree_state.length ?? 0) <= 1) {
      if (card.contains(document.activeElement)) tasks.focus();
      card.hidden = true;
    }
  };
  card.onkeydown = event => {
    if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229
      || (event.target as Element).closest("details[open]") !== card) return;
    event.preventDefault();
    card.open = false;
    tasks.focus();
  };
  card.addEventListener("focusin", event => {
    const target = event.target;
    if (target instanceof HTMLElement && target.matches("code[tabindex]")) window.getSelection()?.selectAllChildren(target);
  });
  return { update };
}
