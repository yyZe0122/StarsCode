// Opt in at the point of the interaction. A retained node must not replay
// its entrance when a hidden workbench or history page becomes visible.
export function reveal(node: HTMLElement, kind: "page" | "message" | "choice") {
  if (document.hidden || !matchMedia("(prefers-reduced-motion: no-preference)").matches ||
      kind === "message" && node.closest('main:not([data-panel="agent"])')) return;
  const name = "motion-" + kind;
  if (node.classList.contains(name)) return;
  const clear = (event: AnimationEvent) => {
    if (event.target !== node) return;
    node.classList.remove(name);
    node.removeEventListener("animationend", clear);
    node.removeEventListener("animationcancel", clear);
  };
  node.addEventListener("animationend", clear);
  node.addEventListener("animationcancel", clear);
  node.classList.add(name);
}
