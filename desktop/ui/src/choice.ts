import { t } from "./i18n";
import { matchText } from "./menu-motion";
import { iconButton } from "./star-icons";
import { bindContextMenu, controlItem, copyItem } from "./context-menu";
import { element } from "./turn";
import "./choice.css";

export type ChoiceItem<T extends string = string> = {
  value: T;
  label: string;
  detail?: string;
  group?: string;
  disabled?: boolean;
};

export interface ChoiceOptions<T extends string = string> {
  items: readonly ChoiceItem<T>[] | (() => readonly ChoiceItem<T>[]);
  value: T | (() => T);
  current(): boolean;
  onPick(value: T): void;
  onCancel?(): void;
  modelMenu?: boolean;
  label?: string;
  onCreate?(query: string): void;
  createLabel?: string;
  onOpen?(panel: ChoicePanel<T>): void;
}

interface ChoicePanel<T extends string> {
  search: HTMLInputElement;
  extra: HTMLElement;
  current(): boolean;
  refresh(): void;
  pick(value: T): void;
}

export function choiceButton(text: string, className = "quiet") {
  const button = element("button", text, className);
  button.type = "button";
  return button;
}

export function modelClose(close: () => void) {
  const button = iconButton(choiceButton("", "quiet model-close"), "close", t("关闭", "Close"));
  button.onclick = close;
  return button;
}

export function modelActions(back: () => void, apply?: HTMLButtonElement) {
  const actions = element("div", "", "model-actions");
  const button = choiceButton(t("返回", "Back"), "model-back");
  button.onclick = event => { if (event.detail <= 1) back(); };
  actions.append(button);
  if (apply) actions.append(apply);
  return actions;
}

export function choiceMenu(label: string, current: () => boolean,
  open: (menu: HTMLElement, live: () => boolean) => void | (() => void), onCancel?: () => void) {
  const root = element("div", "", "choice-field");
  const menu = element("section", "", "choice-menu");
  const trigger = choiceButton("", "choice-trigger");
  menu.popover = "auto";
  menu.setAttribute("aria-label", label);
  trigger.popoverTargetElement = menu;
  trigger.setAttribute("aria-haspopup", "dialog");
  menu.setAttribute("role", "dialog");
  root.append(trigger, menu);
  const focus = () => trigger.focus({ preventScroll: true });
  let generation = 0;
  let cleanup: (() => void) | undefined;
  function close() {
    if (menu.matches(":popover-open")) {
      menu.hidePopover();
      focus();
    }
  }
  function cancel() {
    if (onCancel && menu.matches(":popover-open") && current()) onCancel();
    close();
  }
  menu.onbeforetoggle = event => {
    const id = ++generation;
    if (event.newState === "closed") {
      cleanup?.();
      cleanup = undefined;
      menu.replaceChildren();
      return;
    }
    const live = () => generation === id && root.isConnected && !trigger.matches(":disabled") && current();
    if (!live()) return event.preventDefault();
    cleanup = open(menu, live) || undefined;
  };
  // Filter text and keys must not edit the owning form or submit it.
  menu.oninput = menu.onchange = event => event.stopPropagation();
  for (const type of ["compositionstart", "compositionend"]) menu.addEventListener(type, event => event.stopPropagation());
  menu.onkeydown = event => {
    event.stopPropagation();
    if (event.key === "Escape" && !event.defaultPrevented && menu.classList.contains("model-menu")) {
      event.preventDefault();
      if (!event.isComposing && event.keyCode !== 229 && !event.repeat) menu.querySelector<HTMLButtonElement>(".model-back")!.click();
      return;
    }
    if (event.isComposing || event.keyCode === 229 || event.defaultPrevented) return;
    if (event.key === "Escape") {
      event.preventDefault();
      cancel();
    } else if (event.key === "Enter" && (event.repeat || event.target instanceof HTMLInputElement)) event.preventDefault();
  };
  return { root, trigger, menu, focus, close, cancel };
}

export function moveChoice(event: KeyboardEvent, search: HTMLInputElement, list: HTMLElement, selector: string) {
  if (event.isComposing || event.keyCode === 229) return;
  if (event.key !== "ArrowDown" && event.key !== "ArrowUp" && !(event.key === "Enter" && event.target === search)) return;
  if (event.target !== search && !list.contains(event.target as Node)) return;
  event.preventDefault();
  const rows = Array.from(list.querySelectorAll<HTMLElement>(selector)).filter(row => row.getClientRects().length);
  const index = rows.indexOf(event.target as HTMLElement);
  if (event.key === "Enter") {
    if (!event.repeat) rows[0]?.click();
  } else if (event.key === "ArrowUp") (index < 0 ? rows.at(-1) : rows[index - 1] ?? search)?.focus();
  else rows[index + 1]?.focus();
}

export function createChoice<T extends string>(options: ChoiceOptions<T>) {
  const title = options.label ?? t("选择", "Choose");
  const items = () => typeof options.items === "function" ? options.items() : options.items;
  let selection = options.value;
  const value = () => typeof selection === "function" ? selection() : selection;
  const field = choiceMenu(title, options.current, (menu, live) => {
    const search = element("input");
    search.type = "search";
    search.autocomplete = "off";
    search.autofocus = true;
    search.placeholder = t("搜索", "Search");
    search.setAttribute("aria-label", search.placeholder + " · " + title);
    const line = element("div", "", "line");
    const cancel = options.modelMenu ? modelClose(field.cancel) : choiceButton(t("取消", "Cancel"));
    if (!options.modelMenu) cancel.onclick = options.onCancel ? () => { if (live()) field.cancel(); } : field.close;
    line.append(search, cancel);
    const list = element("div", "", "choice-list");
    const extra = element("div", "", "choice-extra");
    menu.append(line, list, extra);
    function pick(next: T) {
      if (!live() || !items().some(item => item.value === next && !item.disabled)) return;
      field.close();
      if (typeof selection !== "function") selection = next;
      options.onPick(next);
      refresh();
    }
    function filter() {
      const query = search.value.toLowerCase();
      list.replaceChildren();
      let group: string | undefined;
      for (const item of items()) {
        if (![item.value, item.label, item.detail, item.group].some(text => text?.toLowerCase().includes(query))) continue;
        if (item.group && group !== item.group) list.append(element("h3", item.group));
        group = item.group;
        const button = choiceButton("", "quiet choice-item");
        button.append(matchText("bdi", item.label, query));
        if (item.detail) button.append(matchText("small", item.detail, query));
        button.disabled = !!item.disabled;
        if (item.value === value()) button.setAttribute("aria-current", "true");
        button.onclick = () => pick(item.value);
        bindContextMenu(button, () => ({ current: live, items: [
          controlItem(button, t("选择此项", "Select item")), copyItem(t("复制名称", "Copy name"), item.label),
        ] }));
        list.append(button);
      }
      if (!list.childElementCount) list.append(element("p", t("没有匹配项", "No matches")));
    }
    let create: HTMLButtonElement | undefined;
    if (options.onCreate) {
      create = choiceButton(options.createLabel ?? t("新建", "Create"));
      create.onclick = () => {
        if (live()) {
          const query = search.value;
          field.close();
          options.onCreate?.(query);
        }
      };
    }
    if (options.modelMenu) menu.append(modelActions(field.cancel, create));
    else if (create) menu.append(create);
    filter();
    search.oninput = filter;
    const move = (event: KeyboardEvent) => moveChoice(event, search, list, "button:enabled");
    search.onkeydown = list.onkeydown = move;
    options.onOpen?.({ search, extra, current: live, refresh: filter, pick });
  }, options.onCancel);
  if (options.modelMenu) field.menu.classList.add("model-menu");
  function refresh() {
    const selected = value();
    const caption = items().find(item => item.value === selected)?.label ?? (selected || title);
    field.trigger.textContent = caption;
    field.trigger.title = title + " · " + caption;
    field.trigger.setAttribute("aria-label", field.trigger.title);
  }
  refresh();
  return { ...field, refresh };
}
