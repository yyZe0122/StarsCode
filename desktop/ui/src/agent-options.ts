import { modelClose } from "./choice";
import { t } from "./i18n";
import { element } from "./turn";

const titles = {
  model: t("模型与职责", "Model and role"),
  prompt: t("临时提示词", "Temporary prompt"),
  subtasks: t("子任务", "Subtasks"),
  presets: t("常用组合", "Saved presets"),
};
type TaskPage = keyof typeof titles;
const tasks = Object.keys(titles) as TaskPage[];
const defaultsTitle = t("默认分配", "Default assignments");

// The two surfaces share navigation, but the settings dialog retains its
// own editor, save queue and receipt checks throughout an assignment edit.
function navigation(choose: (page: TaskPage) => void, defaults?: () => void) {
  const root = element("nav", "", "agent-options-nav");
  root.setAttribute("aria-label", t("Agent 选项", "Agent options"));
  root.append(element("h3", t("本次任务", "This task")));
  const buttons = tasks.map(page => {
    const button = element("button", titles[page], "quiet");
    button.setAttribute("aria-controls", "turn-" + page);
    button.onclick = () => choose(page);
    root.append(button);
    return button;
  });
  const global = element("button", defaultsTitle, "quiet");
  global.setAttribute("aria-controls", "settings-body");
  if (defaults) global.onclick = defaults;
  else global.setAttribute("aria-current", "page");
  root.append(element("h3", t("全局设置", "Global settings")), global);
  root.onkeydown = event => {
    if (event.isComposing || !(event.target instanceof HTMLButtonElement)) return;
    const items = [...buttons, global].filter(button => !button.disabled);
    const index = items.indexOf(event.target);
    const next = event.key === "ArrowDown" ? (index + 1) % items.length
      : event.key === "ArrowUp" ? (index + items.length - 1) % items.length
      : event.key === "Home" ? 0 : event.key === "End" ? items.length - 1 : -1;
    if (next < 0) return;
    event.preventDefault();
    items[next].focus();
  };
  return { root, buttons, global };
}

export function createAgentOptions(panel: HTMLElement, trigger: HTMLButtonElement, pages: Record<TaskPage, HTMLElement>,
  available: () => boolean, selectChild: () => void) {
  const bindings = document.querySelector<HTMLButtonElement>("#settings-edit-bindings")!;
  const local = navigation(select, defaults);
  const shortcut = element("button", t("调整子任务与网页默认分配 →", "Subtask and web defaults →"), "quiet");
  shortcut.onclick = defaults;
  pages.subtasks.append(shortcut);
  const header = element("header", "", "line agent-options-header");
  const title = element("h3");
  header.append(title, modelClose(dismiss));
  panel.setAttribute("role", "dialog");
  panel.append(local.root, header);
  for (const key of tasks) {
    const page = pages[key];
    page.id = "turn-" + key;
    page.classList.add("agent-options-page");
    page.setAttribute("aria-label", titles[key]);
    panel.append(page);
  }

  function select(page: TaskPage) {
    title.textContent = titles[page];
    tasks.forEach((key, index) => {
      pages[key].hidden = key !== page;
      local.buttons[index].autofocus = key === page;
      if (key === page) local.buttons[index].setAttribute("aria-current", "page");
      else local.buttons[index].removeAttribute("aria-current");
    });
    if (page === "subtasks") selectChild();
  }
  select("model");
  trigger.onclick = () => select("model");

  function open(page: TaskPage) {
    const button = local.buttons[tasks.indexOf(page)];
    if (!available() || button.disabled) return;
    select(page);
    if (!panel.matches(":popover-open")) panel.showPopover();
    button.focus({ preventScroll: true });
  }
  function focusTrigger() {
    const source = trigger.getClientRects().length ? trigger : document.querySelector<HTMLElement>(".composer-more")!;
    source.focus({ preventScroll: true });
  }
  function dismiss() {
    panel.hidePopover();
    const source = document.activeElement;
    if (!(source instanceof HTMLButtonElement && source.popoverTargetElement === panel)) focusTrigger();
  }
  panel.addEventListener("toggle", event => {
    if (event.newState === "closed" && document.activeElement === document.body && available()
      && !document.querySelector("dialog:modal, :popover-open")) focusTrigger();
  });
  function defaults() {
    if (bindings.disabled) return;
    dismiss();
    bindings.click();
  }
  function access() {
    local.global.disabled = shortcut.disabled = bindings.disabled;
    local.global.title = shortcut.title = bindings.disabled ? t("请先连接支持配置管理的 Core 并核实配置。",
      "Connect with configuration access and check settings first.") : "";
  }
  new MutationObserver(access).observe(bindings, { attributeFilter: ["disabled"] });
  access();

  let globalTabs: HTMLButtonElement[] = [];
  function refreshTabs() {
    const ready = available();
    globalTabs.forEach((button, index) => {
      button.disabled = !ready || local.buttons[index].disabled;
    });
  }
  function attach(dialog: HTMLDialogElement, close: (after: () => void) => void) {
    const global = navigation(page => close(() => open(page)));
    dialog.prepend(global.root);
    const repair = element("button", t("修复默认分配", "Repair default assignments"), "quiet agent-repair");
    repair.onclick = () => bindings.click();
    dialog.querySelector("#settings-diagnostic")!.after(repair);
    globalTabs = global.buttons;
    return refreshTabs;
  }
  function presets(enabled: boolean) {
    const button = local.buttons[tasks.indexOf("presets")];
    button.disabled = !enabled;
    button.title = enabled ? "" : t("常用组合需要连接持久 Core。", "Connect to a persistent Core to use presets.");
    if (!enabled && !pages.presets.hidden) select("model");
    refreshTabs();
  }
  return { select, open, dismiss, attach, presets };
}
