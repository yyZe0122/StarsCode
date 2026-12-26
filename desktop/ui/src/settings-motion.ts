// Editors own their own focus and receipt lifetimes. Only keep a place in
// the persistent, local preference pages for this opening of the dialog.
export function installSettingsMotion() {
  const panel = document.getElementById("settings-panel") as HTMLDialogElement;
  const nav = document.getElementById("settings-home")!;
  const title = document.getElementById("settings-title")!;
  const places = new Map<HTMLElement, { top: number; focus?: HTMLElement }>();
  let active: HTMLElement | null = null;
  for (const id of ["appearance-page", "preferences-page", "about-page"]) {
    const page = document.getElementById(id)!;
    page.addEventListener("scroll", () => {
      if (panel.open && !page.hidden) places.set(page, { ...places.get(page), top: page.scrollTop });
    });
    page.addEventListener("focusin", event => {
      const field = event.target as HTMLElement;
      if (field.closest("dialog, [popover]") === panel) places.set(page, { top: page.scrollTop, focus: field });
    });
  }
  function position() {
    if (!active || !active.offsetWidth) return;
    nav.style.setProperty("--tab-x", active.offsetLeft + "px");
    nav.style.setProperty("--tab-y", active.offsetTop + "px");
    nav.style.setProperty("--tab-w", active.offsetWidth + "px");
    nav.style.setProperty("--tab-h", active.offsetHeight + "px");
  }
  const size = new ResizeObserver(position);
  Array.from(nav.children).forEach(child => size.observe(child));
  const changes = new MutationObserver(() => {
    if (!panel.open) {
      places.clear();
      active = null;
      delete panel.dataset.direction;
      return;
    }
    const button = nav.querySelector<HTMLElement>('button[aria-current="page"]');
    if (button === active) return;
    if (active && button) {
      const order = Array.from(nav.children);
      panel.dataset.direction = order.indexOf(active) < order.indexOf(button) ? "forward" : "back";
    }
    active = button;
    position();
    if (!button) return;
    const page = document.getElementById(button.getAttribute("aria-controls")!)!;
    const place = places.get(page);
    if (!place) return;
    page.scrollTop = place.top;
    if (document.activeElement === title && place.focus && page.contains(place.focus)) {
      const field = place.focus.getBoundingClientRect();
      const bounds = page.getBoundingClientRect();
      if (field.top >= bounds.top && field.bottom <= bounds.bottom) place.focus.focus({ preventScroll: true });
    }
  });
  changes.observe(nav, { subtree: true, attributeFilter: ["aria-current"] });
  changes.observe(panel, { attributeFilter: ["open"] });
}
