import { t } from "./i18n";
import { resizeConversation } from "./output";
import type { ThreadSession } from "./session";
import { iconButton } from "./star-icons";
import { element } from "./turn";
import type { Mode } from "./types";

type Dock = { open: boolean; width: number | null };
const initial: Dock = { open: true, width: null };
const key = "starscode.inspector.dock";
const minimum = 288, maximum = 672;
const limit = () => Math.min(maximum, Math.floor(innerWidth * 0.4));
const constrain = (px: number) => Math.max(minimum, Math.min(limit(), Math.round(px)));

function valid({ open, width }: Dock) {
  return typeof open === "boolean" && (width === null || Number.isInteger(width) && width >= minimum && width <= maximum);
}

function notice(message: string) {
  const host = document.querySelector("dialog:modal:not(:has(dialog:modal))") ?? document.body;
  host.querySelector(".dock-notice")?.remove();
  const label = element("div", message, "context-copy-status dock-notice");
  label.setAttribute("role", "status");
  host.append(label);
  window.setTimeout(() => label.remove(), 3500);
}

function load(): Dock {
  try {
    const raw = localStorage.getItem(key);
    if (raw === null) return initial;
    const { open, width } = JSON.parse(raw);
    if (valid({ open, width })) return { open, width };
  } catch { /* Fall back to the automatic layout without overwriting the stored value. */ }
  notice(t("无法读取右栏偏好，已使用默认布局。", "Could not read side panel preferences. Using the default layout."));
  return initial;
}

export function createInspectorDock(session: ThreadSession, drawer: HTMLElement, dismiss: HTMLElement,
  enabled: () => boolean, toggle: (open: boolean) => void) {
  const handle = element("div", "", "drawer-resize");
  handle.tabIndex = 0;
  handle.setAttribute("role", "separator");
  handle.setAttribute("aria-orientation", "vertical");
  handle.setAttribute("aria-controls", drawer.id);
  handle.setAttribute("aria-label", t("调整右栏宽度", "Resize side panel"));
  handle.setAttribute("aria-valuemin", String(minimum));
  handle.title = t("拖动或按左右键调宽，双击或按 Enter 恢复默认", "Drag or use Left and Right to resize. Double-click or press Enter to reset.");
  handle.setAttribute("aria-description", handle.title);
  drawer.prepend(handle);
  const reset = iconButton(element("button", "", "quiet drawer-reset"), "undo", t("恢复右栏默认宽度", "Reset side panel width"));
  handle.hidden = reset.hidden = true;
  dismiss.before(reset);

  let mode: Mode | undefined;
  let value = initial;
  let applied: number | null = null;
  let drag: { id: number; x: number; width: number } | undefined;
  const width = () => Math.round(drawer.getBoundingClientRect().width);
  function measure() {
    if (handle.hidden || drawer.hidden) return;
    handle.setAttribute("aria-valuemax", String(limit()));
    handle.setAttribute("aria-valuenow", String(width()));
  }
  new ResizeObserver(measure).observe(drawer);

  // Keep the requested width even while the window can only show a smaller one.
  function paint(requested = value.width) {
    const px = enabled() && requested !== null ? constrain(requested) : null;
    if (px === applied) return;
    applied = px;
    resizeConversation(() => {
      if (px === null) document.body.style.removeProperty("--task-width");
      else document.body.style.setProperty("--task-width", px + "px");
    });
  }

  function sync() {
    const { connection } = session;
    const changed = connection.status === "connected" && connection.negotiated.mode !== mode;
    if (changed) {
      mode = connection.negotiated.mode;
      value = mode === "persistent" ? load() : initial;
    }
    if (!changed && handle.hidden === !enabled()) return;
    drag = undefined;
    handle.hidden = !enabled();
    reset.hidden = handle.hidden || value.width === null;
    paint();
    measure();
  }

  const dock = () => ({ ...value });
  function setDock({ open, width }: Dock, resizing = false) {
    if (!valid({ open, width })) return;
    drag = undefined;
    value = { open, width };
    paint();
    reset.hidden = !enabled() || width === null;
    if (!resizing && enabled()) toggle(open);
    if (mode !== "persistent") return;
    try {
      const data = JSON.stringify(value);
      localStorage.setItem(key, data);
      if (localStorage.getItem(key) !== data) throw new Error();
    } catch {
      notice(t("右栏偏好未能保存，仅在本窗口生效。", "Side panel preferences could not be saved. Changes apply only to this window."));
    }
  }

  function resize(width: number | null) {
    if (enabled()) setDock({ ...value, width }, true);
  }
  reset.onclick = () => {
    handle.focus({ preventScroll: true });
    resize(null);
  };
  handle.ondblclick = () => resize(null);
  handle.onkeydown = event => {
    if (event.defaultPrevented || event.isComposing || event.keyCode === 229 || event.altKey || event.ctrlKey || event.metaKey) return;
    const px = event.key === "ArrowLeft" ? width() + 16 : event.key === "ArrowRight" ? width() - 16
      : event.key === "Home" ? minimum : event.key === "End" ? limit() : event.key === "Enter" ? null : undefined;
    if (px === undefined) return;
    event.preventDefault();
    const next = px === null ? null : constrain(px);
    if (next === null || next !== width()) resize(next);
  };
  handle.onpointerdown = event => {
    if (event.button !== 0 || !event.isPrimary) return;
    event.preventDefault();
    handle.focus({ preventScroll: true });
    handle.setPointerCapture(event.pointerId);
    drag = { id: event.pointerId, x: event.clientX, width: width() };
  };
  handle.onpointermove = event => {
    if (event.pointerId === drag?.id) paint(drag.width + drag.x - event.clientX);
  };
  handle.onpointerup = event => {
    if (event.pointerId !== drag?.id) return;
    const px = constrain(drag.width + drag.x - event.clientX);
    if (px !== drag.width) resize(px);
    else cancel();
  };
  function cancel() {
    drag = undefined;
    paint();
  }
  handle.onlostpointercapture = handle.onpointercancel = cancel;
  window.addEventListener("resize", () => { cancel(); measure(); });
  return { dock, setDock, sync };
}
