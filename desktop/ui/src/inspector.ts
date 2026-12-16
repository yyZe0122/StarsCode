import { t } from "./i18n";
import { resizeConversation } from "./output";
import type { ThreadSession } from "./session";
import { element } from "./turn";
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
    resizeConversation(() => {
      panel.close();
      show();
      focused.focus({ preventScroll: true });
    });
  }
  drawer.onchange = resize;
  document.addEventListener("close", resize, true);
  return show;
}

export function createInspector(session: ThreadSession, leaveHistory: () => void) {
  const panel = document.querySelector<HTMLDialogElement>("#diff-panel")!;
  const changes = document.getElementById("inspect-diff")!;
  const chatChanges = document.getElementById("chat-diff")!;
  const diff = createWorkspaceDiff(session);
  const show = bindDrawer(panel, hide, close);
  const tasks = document.getElementById("inspect")!;
  const subtasks = document.getElementById("subtask-summary")!;
  const card = document.querySelector<HTMLDetailsElement>("#task-card")!;
  const summary = card.querySelector("summary")!;
  let origin = changes;
  let generation = -1;

  function hide() {
    resizeConversation(() => {
      diff.clear();
      panel.close();
    });
    changes.setAttribute("aria-expanded", "false");
    chatChanges.setAttribute("aria-expanded", "false");
    origin = changes;
  }

  function close() {
    const trigger = origin;
    hide();
    const target = [trigger, chatChanges, changes, tasks, document.getElementById("retry")!, document.getElementById("connection")!]
      .find(item => item.isConnected && !item.closest("[hidden]") && !item.matches(":disabled"));
    target?.focus({ preventScroll: true });
  }

  function update() {
    changes.hidden = !!session.root || !diff.available();
    chatChanges.hidden = !session.root || !diff.available();
    if (panel.open && !diff.current()) {
      if (panel.contains(document.activeElement)) close();
      else hide();
    }
    if (generation !== session.generation) {
      generation = session.generation;
      card.open = false;
    }
    card.hidden = !session.root || (!card.open && session.root.tree_state.length <= 1);
  }

  function openChanges(trigger: HTMLElement) {
    if (!diff.available() || !trigger.isConnected) return;
    origin = trigger;
    changes.setAttribute("aria-expanded", "true");
    chatChanges.setAttribute("aria-expanded", "true");
    if (!panel.open) resizeConversation(show);
    diff.open();
    document.getElementById("diff-view")!.focus({ preventScroll: true });
  }

  function reviewButton() {
    if (!diff.available()) return;
    const button = element("button", t("查看项目改动", "Review project changes"), "interaction-diff");
    button.type = "button";
    button.setAttribute("aria-controls", panel.id);
    button.setAttribute("aria-haspopup", "dialog");
    // Approval summaries are untrusted text. Only the workspace is known.
    button.onclick = () => openChanges(button);
    return button;
  }

  for (const trigger of [changes, chatChanges]) {
    trigger.onclick = () => panel.open ? close() : openChanges(trigger);
  }
  document.getElementById("close-inspector")!.onclick = close;
  function showTree() {
    leaveHistory();
    card.hidden = false;
    card.open = true;
    summary.focus({ preventScroll: true });
    card.scrollIntoView({ block: "start" });
  }
  tasks.onclick = showTree;
  subtasks.onclick = () => {
    showTree();
    const failed = card.querySelector<HTMLElement>("#tasks ul .task > .state[data-state=failed]");
    if (!failed) return;
    for (let list = failed.closest("ul"); list && list.id !== "tasks"; list = list.parentElement!.closest("ul")) {
      list.hidden = false;
      list.parentElement!.querySelector(":scope > .task > .branch")!.setAttribute("aria-expanded", "true");
    }
    failed.focus({ preventScroll: true });
    failed.closest(".task")!.scrollIntoView({ block: "nearest" });
  };
  card.ontoggle = () => {
    tasks.setAttribute("aria-expanded", String(card.open));
    subtasks.setAttribute("aria-expanded", String(card.open));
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
  return { update, reviewButton, hideDiff() { if (panel.open) hide(); } };
}
