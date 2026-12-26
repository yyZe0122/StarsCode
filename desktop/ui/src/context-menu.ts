import { t } from "./i18n";
import { iconButton } from "./star-icons";
import { element } from "./turn";
import "./context-menu.css";

export interface MenuItem {
  label: string;
  run(event: MouseEvent | KeyboardEvent): void;
  disabled?: string;
  danger?: boolean;
  separator?: boolean;
  shortcut?: string;
}

interface ContextMenu {
  items: MenuItem[];
  titleFrom?: HTMLElement;
  current?(): boolean;
}

type Source = HTMLElement | SVGElement;
let active: { source: Source; cleanup(): void } | undefined;
let singleton: HTMLDivElement | undefined;
let copySequence = 0;
function popup() {
  if (singleton) return singleton;
  const menu = element("div", "", "context-menu");
  menu.popover = "auto";
  menu.setAttribute("role", "menu");
  menu.setAttribute("aria-label", t("操作", "Actions"));
  menu.tabIndex = -1;
  singleton = menu;
  return menu;
}

export function contextMenuInside(view: HTMLElement) {
  return !!active && view.contains(active.source);
}

export function controlItem(button: HTMLButtonElement,
  label = (!button.classList.contains("icon") && button.textContent!.trim()) || button.getAttribute("aria-label") || button.title,
  run: MenuItem["run"] = () => button.click()): MenuItem {
  const blocked = () => button.matches(":disabled") || button.ariaDisabled === "true";
  return { label, disabled: blocked() ? button.getAttribute("aria-description") || button.title || t("暂不可用", "Unavailable") : "", run(event) {
    if (button.isConnected && !button.closest("[hidden], [inert]") && !blocked()) run(event);
  } };
}

export function copyItem(label: string, value: string): MenuItem {
  return { label, run: async () => {
    const host = singleton!.parentElement!;
    const request = ++copySequence;
    const notice = element("div", "", "context-copy-status");
    notice.setAttribute("role", "status");
    try {
      await navigator.clipboard.writeText(value);
      notice.classList.add("sc-copied");
      notice.textContent = t("已复制", "Copied");
    } catch {
      notice.textContent = t("复制失败，请手动复制", "Copy failed. Copy manually.");
    }
    if (request !== copySequence || !host.isConnected || host !== document.body && !host.matches("dialog:modal, :popover-open")) return;
    host.querySelector(".context-copy-status")?.remove();
    host.append(notice);
    window.setTimeout(() => notice.remove(), 1400);
  } };
}

export const copyPath = (path: string) => copyItem(t("复制路径", "Copy path"), path);
export const copyModel = (ref: string) => copyItem(t("复制模型引用", "Copy model reference"), ref);

export function disclosureItem(details: HTMLDetailsElement): MenuItem {
  const open = details.open;
  return { label: open ? t("收起详情", "Collapse details") : t("展开详情", "Expand details"),
    run: () => { details.open = !open; } };
}

export function menuButton(label: string) {
  const button = iconButton(element("button", "", "quiet context-trigger"), "more", label);
  button.type = "button";
  button.setAttribute("aria-haspopup", "menu");
  button.setAttribute("aria-expanded", "false");
  return button;
}

export function closeContextMenu() {
  if (singleton?.matches(":popover-open")) singleton.hidePopover();
  else active?.cleanup(); // Removing a popover's host can skip beforetoggle.
}

// A menu in Settings must stay inside the modal. A menu in the guidance
// popover must be its descendant so opening it doesn't dismiss the queue.
export function openContextMenu(source: Source, { items, current, titleFrom }: ContextMenu, point?: MouseEvent) {
  closeContextMenu();
  if (!items.length) return;
  const menu = popup();
  const host = source.closest("dialog:modal, :popover-open");
  const description = titleFrom?.title;
  const valid = () => source.isConnected && !source.closest("[hidden], [inert]")
    && (!titleFrom || titleFrom.isConnected && titleFrom.title === description)
    && (!host || host.matches("dialog:modal, :popover-open")) && (!current || current());
  if (!valid()) return;
  (host ?? document.body).append(menu);
  const restore = () => {
    closeContextMenu();
    if (valid()) source.focus({ preventScroll: true });
  };
  const buttons: HTMLButtonElement[] = [];
  const actions: MenuItem[] = [];
  const execute = (index: number, event: MouseEvent | KeyboardEvent) => {
    if (index < 0 || !menu.matches(":popover-open") || !menu.contains(buttons[index])) return;
    if (!valid()) return closeContextMenu();
    restore();
    if (valid()) actions[index].run(event);
  };
  menu.replaceChildren();
  for (const item of items) {
    if (item.separator && menu.childElementCount) menu.append(element("hr"));
    const button = element("button", item.label, "quiet");
    button.type = "button";
    button.setAttribute("role", "menuitem");
    button.tabIndex = -1;
    if (item.shortcut) button.append(element("kbd", item.shortcut));
    if (item.danger) button.classList.add("danger");
    if (item.disabled) {
      button.disabled = true;
      button.title = item.disabled;
      button.setAttribute("aria-description", item.disabled);
    } else {
      const index = buttons.length;
      buttons.push(button);
      actions.push(item);
      button.onclick = event => { if (event.detail <= 1) execute(index, event); };
    }
    menu.append(button);
  }
  if (description) {
    const note = element("p", description, "context-description");
    note.id = "context-description";
    menu.setAttribute("aria-describedby", note.id);
    menu.append(note);
  }
  menu.onkeydown = event => {
    const key = event.key;
    if (event.defaultPrevented) return;
    if (event.isComposing || event.keyCode === 229 || event.repeat && key === "Escape") {
      if (key === "Enter" || key === " " || key === "Escape") event.preventDefault();
      return;
    }
    if (key === "Tab") return restore();
    if (!["ArrowUp", "ArrowDown", "Home", "End", "Enter", " ", "Escape"].includes(key)) return;
    event.preventDefault();
    event.stopPropagation();
    if (key === "Escape") return restore();
    if (!buttons.length) return;
    const index = buttons.indexOf(document.activeElement as HTMLButtonElement);
    if (key === "Enter" || key === " ") {
      if (!event.repeat && !event.ctrlKey && !event.altKey && !event.shiftKey && !event.metaKey) execute(index, event);
      return;
    }
    const next = key === "Home" ? 0 : key === "End" ? buttons.length - 1
      : key === "ArrowUp" ? (index + buttons.length - 1) % buttons.length : (index + 1) % buttons.length;
    buttons[next].focus();
  };
  const observer = new MutationObserver(() => {
    if (!menu.matches(":popover-open") || !valid()) closeContextMenu();
  });
  const scroll = (event: Event) => {
    if (event.target instanceof Node && event.target.contains(source)) closeContextMenu();
  };
  const cleanup = () => {
    active = undefined;
    observer.disconnect();
    document.removeEventListener("scroll", scroll, true);
    host?.removeEventListener("beforetoggle", closeContextMenu);
    window.removeEventListener("resize", closeContextMenu);
    if (source.classList.contains("context-trigger")) source.setAttribute("aria-expanded", "false");
    menu.onbeforetoggle = menu.onkeydown = null;
    if (description) menu.removeAttribute("aria-describedby");
    delete menu.dataset.placed;
    menu.replaceChildren();
    if (!menu.isConnected) menu.remove();
  };
  menu.onbeforetoggle = event => { if (event.newState === "closed") cleanup(); };
  menu.showPopover();
  active = { source, cleanup };
  menu.scrollTop = 0;
  const rect = source.getBoundingClientRect();
  const x = point?.clientX ?? rect.left;
  const y = point?.clientY ?? rect.bottom + 4;
  const { width, height } = menu.getBoundingClientRect();
  const left = x + width > innerWidth - 8 ? (point?.clientX ?? rect.right) - width : x;
  const top = y + height > innerHeight - 8 ? (point?.clientY ?? rect.top - 4) - height : y;
  menu.style.left = Math.max(8, Math.min(left, innerWidth - width - 8)) + "px";
  menu.style.top = Math.max(8, Math.min(top, innerHeight - height - 8)) + "px";
  menu.style.transformOrigin = (left < x ? "right" : "left") + (top < y ? " bottom" : " top");
  menu.dataset.placed = "";
  if (source.classList.contains("context-trigger")) source.setAttribute("aria-expanded", "true");
  (buttons[0] ?? menu).focus({ preventScroll: true });
  observer.observe(document.body, { childList: true, subtree: true, attributeFilter: ["hidden", "inert", "open", "disabled"] });
  if (titleFrom) observer.observe(titleFrom, { attributeFilter: ["title"] });
  document.addEventListener("scroll", scroll, true);
  host?.addEventListener("beforetoggle", closeContextMenu);
  window.addEventListener("resize", closeContextMenu);
}

function nativeTarget(target: Element, point?: MouseEvent) {
  const field = target.closest<HTMLInputElement>("input, textarea, select, [contenteditable]");
  if (field && !["checkbox", "radio", "button", "range", "file", "submit", "reset"].includes(field.type)) return true;
  const selection = window.getSelection();
  if (!selection?.rangeCount || selection.isCollapsed) return false;
  const range = selection.getRangeAt(0);
  return range.intersectsNode(target) && !!range.toString() && (!point || Array.from(range.getClientRects()).some(rect =>
    point.clientX >= rect.left && point.clientX <= rect.right && point.clientY >= rect.top && point.clientY <= rect.bottom));
}

function pointer(event: MouseEvent | KeyboardEvent) {
  return event instanceof MouseEvent && event.button === 2 ? event : undefined;
}

export function installDesktopMenus() {
  // Leave editing and genuine selection hits to the filtered native menu.
  // Other events bubble to the nearest object. Unclaimed space stays quiet.
  document.addEventListener("contextmenu", event => {
    if (singleton?.contains(event.target as Node)) {
      event.preventDefault();
      event.stopPropagation();
    } else if (nativeTarget(event.target as Element, pointer(event))) {
      closeContextMenu();
      event.stopPropagation();
    }
  }, true);
  document.addEventListener("contextmenu", event => {
    if (!event.defaultPrevented) {
      event.preventDefault();
      closeContextMenu();
    }
  });
  window.addEventListener("keydown", event => {
    if (event.isComposing || event.keyCode === 229 || event.metaKey) return;
    const key = event.key.toLowerCase();
    if (["f5", "f12", "browserback", "browserforward", "browserrefresh", "browserhome"].includes(key)
        || event.altKey && !event.ctrlKey && ["arrowleft", "arrowright", "home"].includes(key)
        || event.ctrlKey && !event.altKey && (["r", "p", "o", "u", "s"].includes(key)
          || event.shiftKey && ["i", "j", "c"].includes(key))) {
      event.preventDefault();
    }
  }, true);
}

export function bindContextMenu(row: Source, build: () => ContextMenu, trigger?: HTMLButtonElement) {
  function show(event: MouseEvent | KeyboardEvent) {
    const target = event.target as Element;
    const point = pointer(event);
    if (event.defaultPrevented || nativeTarget(target, point)) return;
    event.preventDefault();
    const options = build();
    const control = target.closest<HTMLElement>("button:enabled, summary, [tabindex]");
    const source = control && row.contains(control) ? control : trigger ?? row;
    if (source === row && !row.matches("button, summary, [tabindex]")) row.tabIndex = -1;
    openContextMenu(source, options, point);
  }
  row.addEventListener("contextmenu", event => show(event as MouseEvent));
  row.addEventListener("keydown", e => {
    const event = e as KeyboardEvent;
    if (event.isComposing || event.keyCode === 229 || event.ctrlKey || event.altKey || event.metaKey) return;
    if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
    if (!event.repeat) show(event);
    else event.preventDefault();
  });
  if (trigger) {
    trigger.popoverTargetElement = popup();
    trigger.onclick = event => {
      event.preventDefault();
      if (event.detail > 1 || trigger.getAttribute("aria-expanded") === "true") return closeContextMenu();
      openContextMenu(trigger, build());
    };
  }
}
