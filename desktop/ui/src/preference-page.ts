import { t } from "./i18n";
import { createActionMenu } from "./composer-actions";
import type { ThreadSession } from "./session";
import type { Mode } from "./types";
import { iconButton, iconReason, starIcon } from "./star-icons";
import { element } from "./turn";
import { fields, keyChoices, keyName, layoutLabels, shortcutKey, shortcuts, tools,
  defaultPreferences, readPreferences, savePreferences, type Layout, type Panels, type Preferences, type Shortcut } from "./workbench-preferences";
import "./preference-page.css";

interface Actions {
  display(): void;
  save(message?: string): void;
  apply(id: Layout): void;
  capture(id: Layout): void;
  reset(id: Layout): void;
}

function button(name: string, action: () => void) {
  const control = element("button", name, "quiet");
  control.type = "button";
  control.onclick = action;
  return control;
}

function check(name: string, checked: boolean, change: (shown: boolean) => void) {
  const field = element("input");
  field.type = "checkbox";
  field.setAttribute("role", "switch");
  field.checked = checked;
  field.onchange = () => change(field.checked);
  const label = element("label");
  label.append(field, element("span", name));
  return label;
}

function keyBindings(value: Preferences, save: Actions["save"]) {
  const section = element("section");
  const reset = button(t("重置全部快捷键", "Reset all shortcuts"), () => {
    value.keys = {};
    section.querySelectorAll("select").forEach(select => { select.value = ""; });
    section.querySelectorAll(".field-error").forEach(error => { error.textContent = ""; });
    save();
  });
  const header = element("div", "", "line");
  header.append(element("h3", t("快捷键", "Shortcuts")), reset);
  const hint = t("选取或按下 Ctrl+Shift 加主键盘 1–9 或 A、E、F、G、H、M。保留 Ctrl+K、系统与编辑快捷键。在编辑框和弹窗中暂停自定义快捷键。",
    "Select or press Ctrl+Shift with 1–9 on the number row or A, E, F, G, H, M. Ctrl+K, system and editing shortcuts are reserved. Custom shortcuts pause in editors and dialogs.");
  section.append(header, element("p", hint));
  const clear = t("未设置", "Unassigned");
  for (const id of Object.keys(shortcuts) as Shortcut[]) {
    const row = element("label", "", "preference-row");
    const select = element("select");
    select.setAttribute("aria-label", shortcuts[id]);
    select.add(new Option(clear, ""));
    for (const key of keyChoices) select.add(new Option(keyName(key), key));
    select.value = value.keys[id] ?? "";
    const error = element("span", "", "field-error");
    error.setAttribute("role", "alert");
    function change(key: string) {
      if (key && !keyChoices.has(key)) {
        select.value = value.keys[id] ?? "";
        error.textContent = t("保留组合。请从列表中选取。", "Reserved shortcut. Choose a combination from the list.");
        return;
      }
      const used = key && (Object.keys(value.keys) as Shortcut[]).find(other => other !== id && value.keys[other] === key);
      if (used) {
        select.value = value.keys[id] ?? "";
        error.textContent = keyName(key) + t(" 已用于「", " is assigned to “") + shortcuts[used] + t("」。", "”.");
        return;
      }
      section.querySelectorAll(".field-error").forEach(notice => { notice.textContent = ""; });
      if (key) value.keys[id] = key;
      else delete value.keys[id];
      select.value = key;
      save();
    }
    select.onchange = () => change(select.value);
    select.onkeydown = event => {
      if (event.isComposing || event.keyCode === 229 || event.repeat || !event.ctrlKey && !event.metaKey
        || ["Control", "Alt", "Shift", "Meta", "Tab"].includes(event.key)) return;
      event.preventDefault();
      const key = shortcutKey(event);
      if (key) change(key);
      else error.textContent = t("保留组合。请从列表中选取。", "Reserved shortcut. Choose a combination from the list.");
    };
    row.append(element("span", shortcuts[id]), select, error);
    section.append(row);
  }
  return section;
}

function layoutOptions(value: Preferences, actions: Actions) {
  const layouts = element("section");
  const hint = element("p");
  const controls: { save: HTMLButtonElement; apply: HTMLButtonElement; details: HTMLElement }[] = [];
  const header = element("div", "", "line");
  const info = button("", () => {
    const expanded = info.getAttribute("aria-expanded") !== "true";
    info.setAttribute("aria-expanded", String(expanded));
    for (const { details } of controls) details.hidden = !expanded;
  });
  info.append(starIcon("info"), t("说明", "Details"));
  info.dataset.readingToggle = "";
  info.setAttribute("aria-label", t("布局说明", "Layout details"));
  info.setAttribute("aria-expanded", "false");
  header.append(element("h3", t("布局", "Layouts")), info);
  const options = element("div", "", "layout-options");
  layouts.append(header, hint, options);
  for (const id of Object.keys(layoutLabels) as Layout[]) {
    const row = element("div", "", "layout-option");
    const name = layoutLabels[id];
    const preview = element("span", "", "theme-preview layout-preview");
    preview.setAttribute("aria-hidden", "true");
    const nav = element("span", "", "preview-nav");
    const dock = element("span", "", "preview-dock");
    preview.append(nav, element("span", "", "preview-reply"), element("span", "", "preview-editor"), dock);
    const apply = button(t("切换", "Apply"), () => actions.apply(id));
    apply.classList.add("apply-layout");
    apply.dataset.visualHint = "";
    const save = button(t("保存当前", "Save current"), () => { actions.capture(id); describe(); });
    const reset = button(t("恢复默认", "Reset"), () => { actions.reset(id); describe(); });
    for (const control of [apply, save, reset]) control.setAttribute("aria-label", control.textContent + " · " + name);
    const caption = element("span");
    caption.append(element("strong", name), element("span", apply.textContent!));
    apply.replaceChildren(preview, caption);
    const details = element("span", "", "layout-details");
    details.id = "layout-details-" + id;
    details.hidden = true;
    function describe() {
      const { left, open, width } = value.layouts[id];
      // Show the stored wide layout on a 1920 px canvas, even in a narrow window.
      nav.hidden = !left;
      dock.hidden = !open;
      const sidebar = left ? 320 : 0;
      const panel = open ? width ?? 384 : 0;
      preview.style.gridTemplateColumns = `${sidebar}fr ${1920 - sidebar - panel}fr ${panel}fr`;
      const right = width === null ? t("自动宽度", "Auto width") : width + " px";
      details.textContent = [left ? t("左栏展开", "Sidebar open") : t("左栏收起", "Sidebar closed"),
        open ? t("右栏展开", "Right panel open") : t("右栏收起", "Right panel closed")].join(" · ") + t(`（${right}）`, ` (${right})`);
      iconReason(apply, details.textContent);
    }
    describe();
    controls.push({ save, apply, details });
    const group = element("div", "", "line");
    group.append(save, reset);
    row.append(apply, group, details);
    options.append(row);
  }
  info.setAttribute("aria-controls", controls.map(({ details }) => details.id).join(" "));
  function setWidth(wide: boolean) {
    hint.textContent = wide
      ? t("保存当前左右栏的显隐和右栏宽度。群星继续按需显示详情。", "Save the current side panels and right panel width. Stars still shows details on demand.")
      : t("窄窗切换仅改变当前左栏。右栏使用浮层，加宽窗口后可保存布局。",
        "In narrow windows, Apply changes only the current sidebar. The right panel floats. Widen the window to save layouts.");
    for (const { save, apply } of controls) {
      if (!wide && document.activeElement === save) apply.focus({ preventScroll: true });
      save.disabled = !wide;
    }
  }
  return { layouts, setWidth };
}

function renderPreferences(page: HTMLElement, status: HTMLElement, value: Preferences, actions: Actions) {
  const { layouts, setWidth } = layoutOptions(value, actions);
  const rows = element("section");
  const choices = element("div", "", "line preference-fields");
  rows.append(element("h3", t("侧栏会话信息", "Sidebar conversations")), choices);
  function update() { actions.display(); actions.save(); }
  for (const id of Object.keys(fields) as (keyof typeof fields)[]) {
    choices.append(check(fields[id], value.fields[id], shown => { value.fields[id] = shown; update(); }));
  }
  const composer = element("section");
  const list = element("div");
  composer.append(element("h3", t("输入区操作", "Composer actions")),
    element("p", t("关闭开关后，该操作移入「更多输入操作」。模型跟随高级选项排序，始终保留当前选择、发送和停止。",
      "Turn off an action to move it to More composer actions. The model moves with advanced options. Current selections, Send and Stop stay available.")), list);
  function order() {
    list.replaceChildren();
    value.order.forEach((id, index) => {
      const row = element("div", "", "preference-row");
      row.append(check(tools[id], !value.hidden.includes(id), shown => {
        value.hidden = value.hidden.filter(item => item !== id);
        if (!shown) value.hidden.push(id);
        update();
      }));
      const group = element("div", "", "line");
      for (const direction of [-1, 1]) {
        const to = index + direction;
        const name = direction < 0 ? t("上移", "Move up") : t("下移", "Move down");
        const move = iconButton(button("", () => {
          value.order.splice(index, 1);
          value.order.splice(to, 0, id);
          update();
          order();
          const buttons = list.children[to].querySelectorAll("button");
          const next = direction < 0 ? 0 : 1;
          (buttons[next].disabled ? buttons[1 - next] : buttons[next]).focus({ preventScroll: true });
        }), direction < 0 ? "up" : "down", name + " · " + tools[id]);
        move.disabled = to < 0 || to >= value.order.length;
        group.append(move);
      }
      row.append(group);
      list.append(row);
    });
  }
  order();
  page.replaceChildren(status, layouts, rows, composer, keyBindings(value, actions.save));
  return setWidth;
}

export function createWorkbenchPreferences(session: ThreadSession, panels: Panels) {
  const page = document.getElementById("preferences-page")!;
  const nav = document.getElementById("navigation")!;
  const wide = matchMedia("(min-width: 68rem)");
  const pinnable = new Set([...Object.keys(shortcuts), "project", "path", "progress", "failed", "guidance", "editor",
    "agent", "workflow", "profiles", "chains", "roleUsage", "density", "theme-system",
    ...Array.from(document.querySelectorAll<HTMLInputElement>("#appearance-page input[name=theme]"), input => "theme-" + input.value),
    ...Array.from(document.querySelectorAll("#settings-home button"), button => button.id)]);
  const arrange = createActionMenu(session);
  let mode: Mode | undefined;
  let value = defaultPreferences();
  let problem = "";
  const status = element("p", "", "preference-status");
  status.setAttribute("role", "status");
  function report(message = "") {
    status.textContent = problem || (mode === "persistent" ? message
      : t("当前偏好仅在本窗口生效。", "Changes apply to this window only."));
    status.classList.toggle("warning", !!problem);
    if (!problem) return;
    const palette = document.querySelector("#command-palette:popover-open .command-body");
    if (!palette && !page.hidden) return;
    const host = palette ?? document.querySelector("dialog:modal:not(:has(dialog:modal))") ?? document.body;
    host.querySelector(".preference-warning")?.remove();
    const notice = element("div", problem, "context-copy-status preference-warning");
    notice.setAttribute("role", "status");
    host.append(notice);
    window.setTimeout(() => notice.remove(), 4000);
  }
  function save(message = "") {
    if (mode === "persistent") {
      try {
        savePreferences(value);
        problem = "";
      } catch {
        problem = t("工作台偏好未能保存，更改仅在本窗口生效。", "Couldn’t save workbench preferences. Changes apply only to this window.");
      }
    }
    report(message);
  }
  function display() {
    for (const [id, shown] of Object.entries(value.fields)) document.body.classList.toggle("show-chat-" + id, shown);
    session.showSessionModels = value.fields.model;
    arrange(value.order, value.hidden);
  }
  function apply(id: Layout) {
    const { left, open, width } = value.layouts[id];
    panels.setNavigation(left);
    if (wide.matches) {
      panels.setDock({ open, width });
      navigation(left);
    }
    report(t("已切换布局。", "Layout applied."));
  }
  function navigation(open: boolean) {
    if (wide.matches && value.navigation !== open) {
      value.navigation = open;
      save();
    }
  }
  let setWidth: (wide: boolean) => void;
  function show() {
    setWidth = renderPreferences(page, status, value, {
      save, display, apply,
      capture(id) {
        if (!wide.matches) return;
        value.layouts[id] = { left: !nav.hidden, ...panels.dock() };
        save(t("已保存当前布局。", "Saved the current layout."));
      },
      reset(id) {
        value.layouts[id] = defaultPreferences().layouts[id];
        save(t("已恢复默认布局，选择「切换」即可使用。", "Default layout restored. Select Apply to use it."));
      },
    });
    setWidth(wide.matches);
    report();
  }
  wide.onchange = () => {
    if (wide.matches) panels.setNavigation(value.navigation);
    if (!page.hidden) setWidth(wide.matches);
  };
  function sync() {
    const { connection } = session;
    if (connection.status !== "connected" || connection.negotiated.mode === mode) return;
    mode = connection.negotiated.mode;
    problem = "";
    value = defaultPreferences();
    if (mode === "persistent") {
      try { value = readPreferences(pinnable); }
      catch { problem = t("无法读取工作台偏好，已使用默认设置。", "Couldn’t read workbench preferences. Using defaults."); }
    }
    display();
    if (wide.matches) panels.setNavigation(value.navigation);
    if (!page.hidden) show();
    else if (problem) report();
  }
  return { sync, show, apply, navigation,
    get value() { return value; },
    canPin: (id: string) => pinnable.has(id),
    togglePin(id: string) {
      if (!pinnable.has(id)) return;
      if (value.pins.includes(id)) value.pins = value.pins.filter(item => item !== id);
      else value.pins.push(id);
      save();
    },
  };
}
