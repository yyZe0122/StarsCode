// Bind only to message editors. Other multi-line fields keep native Enter.
export function submitOnEnter(input: HTMLTextAreaElement, submit: () => void) {
  let composing = false;
  input.setAttribute("aria-keyshortcuts", "Enter");
  input.addEventListener("compositionstart", () => { composing = true; });
  input.addEventListener("compositionend", () => { composing = false; });
  input.addEventListener("keydown", event => {
    if (event.defaultPrevented || event.key !== "Enter" || composing || event.isComposing || event.keyCode === 229
      || event.shiftKey || event.ctrlKey || event.altKey || event.metaKey) return;
    event.preventDefault();
    if (!event.repeat && !input.readOnly) submit();
  });
  return () => composing;
}
