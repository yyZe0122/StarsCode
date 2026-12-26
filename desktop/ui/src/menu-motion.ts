// Read the opener once, before the top layer takes focus. The hit area is
// already at its destination while the entrance is painted.
export function installMenuMotion() {
  document.addEventListener("beforetoggle", event => {
    const menu = event.target;
    if ((event as ToggleEvent).newState !== "open" || !(menu instanceof HTMLElement)
        || !menu.matches(".choice-menu, .model-picker, #command-palette")) return;
    const opener = "source" in event && event.source instanceof HTMLElement ? event.source : document.activeElement;
    if (!(opener instanceof HTMLElement) || opener === document.body) {
      delete menu.dataset.placement;
      menu.style.removeProperty("--opener-x");
      menu.style.removeProperty("--opener-y");
      return;
    }
    const { left, width, top, bottom } = opener.getBoundingClientRect();
    const above = top > innerHeight - bottom;
    menu.style.setProperty("--opener-x", left + width / 2 + "px");
    menu.style.setProperty("--opener-y", (above ? innerHeight - top : bottom) + "px");
    menu.dataset.placement = above ? "above" : "below";
  }, true);
}

// Use text nodes even when the matching label comes from a project or model.
export function matchText(tag: "bdi" | "small", text: string, query: string) {
  const node = document.createElement(tag);
  const index = query ? text.toLowerCase().indexOf(query) : -1;
  if (index < 0) node.textContent = text;
  else {
    const mark = document.createElement("mark");
    mark.className = "sc-match";
    mark.textContent = text.slice(index, index + query.length);
    node.append(text.slice(0, index), mark, text.slice(index + query.length));
  }
  return node;
}
