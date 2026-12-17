// A saved edit can rebuild the form while a popover owns focus. Match the
// logical field within the same editor, never a sibling at the old DOM index.
function controlKey(node: HTMLElement) {
  const row = node.closest<HTMLElement>(".provider-reference");
  const label = node.closest("label")?.firstChild;
  const id = node.id || node.getAttribute("name")
    || (node instanceof HTMLInputElement && node.closest(".official-choice") ? node.value : "")
    || (label instanceof Text || label instanceof HTMLSpanElement ? label.textContent : "")
    || node.getAttribute("aria-label") || (node.matches("button, summary") ? node.textContent : "");
  if (id) return JSON.stringify([row?.dataset.reference, node.tagName, node.getAttribute("type"), id]);
}

export function editorFocus(node: Element | null) {
  if (!(node instanceof HTMLElement)) return;
  const scope = node.closest<HTMLElement>("[data-editor-scope]")?.dataset.editorScope;
  if (!scope) return;
  const key = controlKey(node);
  const range = node instanceof HTMLInputElement || node instanceof HTMLTextAreaElement
    ? [node.selectionStart, node.selectionEnd] : undefined;
  return () => {
    const form = document.querySelector<HTMLElement>("#settings-editor > [data-editor-scope]");
    if (!key || form?.dataset.editorScope !== scope) return false;
    const matches = Array.from(form.querySelectorAll<HTMLElement>("input, select, textarea, button, summary"))
      .filter(field => controlKey(field) === key);
    const field = matches[0];
    if (matches.length !== 1 || field.matches(":disabled")) return false;
    if (field.parentElement?.closest("[hidden]")) return false;
    if (field instanceof HTMLInputElement && field.previousElementSibling?.classList.contains("choice-field")) field.hidden = false;
    for (let parent = field.closest("details"); parent; parent = parent.parentElement?.closest("details") ?? null) parent.open = true;
    field.focus({ preventScroll: true });
    if (range && (field instanceof HTMLInputElement || field instanceof HTMLTextAreaElement) && field.selectionStart !== null) {
      field.setSelectionRange(range[0], range[1]);
    }
    return document.activeElement === field;
  };
}
