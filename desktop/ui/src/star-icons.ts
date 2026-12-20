// Tabler Icons v3.58.0 · Copyright (c) 2020-2026 Paweł Kuna · MIT (tabler-icons-LICENSE.txt).
// https://github.com/tabler/tabler-icons/tree/v3.58.0/icons/outline
// Joined absolute subpaths and replaced the SVG wrappers with a shared, decorative DOM element.
const paths = {
  // Original desktop controls.
  more: "M5 12v.1M12 12v.1M19 12v.1",
  preview: "M2 12q10-16 20 0-10 16-20 0zM15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0",
  fit: "M3 9V4h5m8 0h5v5m0 6v5h-5m-8 0H3v-5M8 9h8v6H8z",
  branch: "M5 7v10M5 16c0-5 14-1 14-9M7 5a2 2 0 1 1-4 0 2 2 0 1 1 4 0M21 5a2 2 0 1 1-4 0 2 2 0 1 1 4 0M7 19a2 2 0 1 1-4 0 2 2 0 1 1 4 0",
  minus: "M5 12h14",
  back: "M20 12H4m7-7-7 7 7 7",
  forward: "M4 12h16m-7-7 7 7-7 7",
  previous: "M15 5l-7 7 7 7",
  next: "M9 5l7 7-7 7",
  up: "M12 20V4m-7 7 7-7 7 7",
  undo: "M9 3 3 9l6 6M4 9h10a6 6 0 0 1 0 12H9",
  trash: "M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15M10 10v7m4-7v7",
  terminal: "M4 6l6 6-6 6m9-1h7",
  key: "M14 12a6 6 0 1 0-3-3l-8 8v4h4v-3h3v-3zM17 7h.1",
  tool: "M3 19l9-9 3 3-9 9-3-3zM7 7l4-4 5 1 5 5-3 3-4-4-2 2-5-3z",
  question: "M5 18a9 9 0 1 1 4 2L3 21l2-3zM9 9a3 3 0 1 1 5 2.2c-1.3 1-2 1.2-2 2.3M12 16.5v.1",
  clock: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 6v6l4 2",
  editor: "M12 4H4v16h16v-8M14 3h7v7M11 13 21 3",
  draft: "M13 3H4v18h16v-8M8 8h3m-3 9 1-4 9-9 3 3-9 9-4 1Z",
  tune: "M3 7h4m5 0h9M3 17h9m5 0h4M7 7a2.5 2.5 0 1 0 5 0 2.5 2.5 0 1 0-5 0M12 17a2.5 2.5 0 1 0 5 0 2.5 2.5 0 1 0-5 0",
  search: "M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0M15 15l6 6",
  bell: "M5 10a7 7 0 0 1 14 0v3l2 4H3l2-4zM10 20q2 2 4 0",
  diff: "M4 7h9M8.5 2.5v9M11 17h9",
  down: "M12 4v16M5 13l7 7 7-7",
  download: "M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5",
  copy: "M8 8h12v13H8zM4 16V3h12",
  pin: "M14 3l7 7-3 1-4 4v4l-9-9h4l4-4zM9.5 14.5 3 21",
  archive: "M3 4h18v4H3zM5 8v12h14V8M10 12h4",
  info: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 11v5m0-9v.1",
  handoff: "M4 18v-2a7 7 0 0 1 7-7h9m-5-5 5 5-5 5",
  check: "m4 12 5 5L20 6",
  close: "M6 6l12 12M18 6 6 18",
  // Tabler Icons v3.58.0 (MIT).
  agent: "M6 6a2 2 0 0 1 2 -2h8a2 2 0 0 1 2 2v4a2 2 0 0 1 -2 2h-8a2 2 0 0 1 -2 -2l0 -4 M12 2v2 M9 12v9 M15 12v9 M5 16l4 -2 M15 14l4 2 M9 18h6 M10 8v.01 M14 8v.01", // robot.svg
  workflow: "M3 17a2 2 0 0 1 2 -2h2a2 2 0 0 1 2 2v2a2 2 0 0 1 -2 2h-2a2 2 0 0 1 -2 -2l0 -2 M15 17a2 2 0 0 1 2 -2h2a2 2 0 0 1 2 2v2a2 2 0 0 1 -2 2h-2a2 2 0 0 1 -2 -2l0 -2 M9 5a2 2 0 0 1 2 -2h2a2 2 0 0 1 2 2v2a2 2 0 0 1 -2 2h-2a2 2 0 0 1 -2 -2l0 -2 M6 15v-1a2 2 0 0 1 2 -2h8a2 2 0 0 1 2 2v1 M12 9l0 3", // sitemap.svg
  star: "M12 17.75l-6.172 3.245l1.179 -6.873l-5 -4.867l6.9 -1l3.086 -6.253l3.086 6.253l6.9 1l-5 4.867l1.179 6.873l-6.158 -3.245",
  planet: "M18.816 13.58c2.292 2.138 3.546 4 3.092 4.9c-.745 1.46 -5.783 -.259 -11.255 -3.838c-5.47 -3.579 -9.304 -7.664 -8.56 -9.123c.464 -.91 2.926 -.444 5.803 .805 M5 12a7 7 0 1 0 14 0a7 7 0 1 0 -14 0",
  settings: "M10.325 4.317c.426 -1.756 2.924 -1.756 3.35 0a1.724 1.724 0 0 0 2.573 1.066c1.543 -.94 3.31 .826 2.37 2.37a1.724 1.724 0 0 0 1.065 2.572c1.756 .426 1.756 2.924 0 3.35a1.724 1.724 0 0 0 -1.066 2.573c.94 1.543 -.826 3.31 -2.37 2.37a1.724 1.724 0 0 0 -2.572 1.065c-.426 1.756 -2.924 1.756 -3.35 0a1.724 1.724 0 0 0 -2.573 -1.066c-1.543 .94 -3.31 -.826 -2.37 -2.37a1.724 1.724 0 0 0 -1.065 -2.572c-1.756 -.426 -1.756 -2.924 0 -3.35a1.724 1.724 0 0 0 1.066 -2.573c-.94 -1.543 .826 -3.31 2.37 -2.37c1 .608 2.296 .07 2.572 -1.065 M9 12a3 3 0 1 0 6 0a3 3 0 0 0 -6 0",
  activity: "M3 12h4l3 8l4 -16l3 8h4",
  usage: "M3 13a1 1 0 0 1 1 -1h4a1 1 0 0 1 1 1v6a1 1 0 0 1 -1 1h-4a1 1 0 0 1 -1 -1l0 -6 M15 9a1 1 0 0 1 1 -1h4a1 1 0 0 1 1 1v10a1 1 0 0 1 -1 1h-4a1 1 0 0 1 -1 -1l0 -10 M9 5a1 1 0 0 1 1 -1h4a1 1 0 0 1 1 1v14a1 1 0 0 1 -1 1h-4a1 1 0 0 1 -1 -1l0 -14 M4 20h14", // chart-bar.svg
  issues: "M18 4a3 3 0 0 1 3 3v8a3 3 0 0 1 -3 3h-5l-5 3v-3h-2a3 3 0 0 1 -3 -3v-8a3 3 0 0 1 3 -3h12 M12 8v3 M12 14v.01", // message-report.svg
  license: "M15 21h-9a3 3 0 0 1 -3 -3v-1h10v2a2 2 0 0 0 4 0v-14a2 2 0 1 1 2 2h-2m2 -4h-11a3 3 0 0 0 -3 3v11 M9 7l4 0 M9 11l4 0",
  chevron: "M6 9l6 6l6 -6", // chevron-down.svg
  plus: "M12 5l0 14 M5 12l14 0",
  refresh: "M20 11a8.1 8.1 0 0 0 -15.5 -2m-.5 -4v4h4 M4 13a8.1 8.1 0 0 0 15.5 2m.5 4v-4h-4",
};

export function starIcon(name: keyof typeof paths): SVGSVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("width", "1em");
  svg.setAttribute("height", "1em");
  svg.setAttribute("fill", "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "2");
  svg.setAttribute("stroke-linecap", "round");
  svg.setAttribute("stroke-linejoin", "round");
  svg.setAttribute("aria-hidden", "true");
  svg.setAttribute("focusable", "false");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", paths[name]);
  if (name === "more") path.setAttribute("stroke-width", "4");
  svg.append(path);
  return svg;
}

export function iconButton(button: HTMLButtonElement, name: keyof typeof paths, title: string) {
  button.classList.add("icon");
  button.title = title;
  button.setAttribute("aria-label", title);
  button.replaceChildren(starIcon(name));
  return button;
}

export function iconReason(button: HTMLButtonElement, reason: string) {
  const name = button.getAttribute("aria-label")!;
  const title = reason ? name + " · " + reason : name;
  if (button.title !== title) button.title = title;
  if (reason) button.setAttribute("aria-description", reason);
  else button.removeAttribute("aria-description");
}

// Keep title intact for native pointer hints and for controls that read it
// when opened. Mirror it for keyboard users in the current top layer.
export function installIconHints() {
  const hint = document.createElement("div");
  hint.className = "icon-hint";
  hint.setAttribute("aria-hidden", "true");
  let source: HTMLElement | undefined;
  function hide() {
    observer.disconnect();
    size.disconnect();
    hint.remove();
    source = undefined;
  }
  function show() {
    if (!source || !source.isConnected || source !== document.activeElement || source.matches(":disabled")
      || !source.matches(":focus-visible")) return hide();
    // A focused control may lose its value, then receive a fresh one.
    if (!source.title) return hint.remove();
    const rect = source.getBoundingClientRect();
    if (rect.bottom <= 0 || rect.top >= innerHeight || rect.right <= 0 || rect.left >= innerWidth || !rect.width) return hint.remove();
    const layer = source.closest("dialog:modal, :popover-open") ?? document.body;
    if (hint.parentElement !== layer) layer.append(hint);
    if (hint.textContent !== source.title) hint.textContent = source.title;
    const { width, height } = hint.getBoundingClientRect();
    const left = rect.left + (rect.width - width) / 2;
    const top = rect.bottom + 6 + height <= innerHeight - 8 ? rect.bottom + 6 : rect.top - height - 6;
    hint.style.left = Math.max(8, Math.min(left, innerWidth - width - 8)) + "px";
    hint.style.top = Math.max(8, top) + "px";
  }
  const observer = new MutationObserver(show);
  const size = new ResizeObserver(show);
  document.addEventListener("focusin", event => {
    if (source) hide();
    const control = event.target as HTMLElement;
    if (!control.matches("button, summary") || !control.matches(":focus-visible")) return;
    if (control.dataset.visualHint === undefined
      && !control.matches(".icon, #connection, .actions .send, .actions .stop, .output-tools > summary")) return;
    source = control;
    observer.observe(control, { attributeFilter: ["title", "disabled", "hidden"] });
    size.observe(control);
    show();
  });
  document.addEventListener("focusout", () => { if (source) hide(); });
  document.addEventListener("pointermove", event => {
    if (source && (event.target as Element).closest("[title]")) hide();
  }, true);
  document.addEventListener("pointerdown", () => { if (source) hide(); }, true);
  document.addEventListener("keydown", event => {
    if (source && (event.key === "Escape" || event.key === "Enter" || event.key === " ")) hide();
  }, true);
  document.addEventListener("scroll", event => { if (source && (event.target as Node).contains(source)) show(); }, true);
  window.addEventListener("resize", () => { if (source) show(); });
  window.addEventListener("blur", hide);
}
