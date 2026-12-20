import { bindContextMenu, controlItem, menuButton } from "./context-menu";
import { t } from "./i18n";
import type { ThreadSession } from "./session";
import type { Tool } from "./workbench-preferences";

// Keep the live buttons and their original handlers. The active model and
// profile travel with task options, but only the options button can be hidden.
export function createActionMenu(session: ThreadSession) {
  const actions = document.getElementById("draft")!.parentElement!.querySelector(".actions")!;
  const send = actions.querySelector(".send-group")!;
  const buttons = {
    attach: actions.querySelector<HTMLButtonElement>(".image-pick")!,
    options: actions.querySelector<HTMLButtonElement>("#task-options")!,
    steer: actions.querySelector<HTMLButtonElement>(".steer-toggle")!,
  };
  const more = menuButton(t("更多输入操作", "More composer actions"));
  more.hidden = true;
  more.classList.add("composer-more");
  send.before(more);
  let overflow: Tool[] = [];
  bindContextMenu(more, () => {
    const { connection, generation, root } = session;
    const items = overflow.map(id => buttons[id]).filter(button => !button.closest("[hidden]") && !button.classList.contains("info-dot"));
    const names = items.map(button => button.getAttribute("aria-label")!);
    return {
      items: items.map((button, i) => controlItem(button, names[i], () => {
        button.click();
        // A CSS-hidden invoker cannot lead Tab into its own popover.
        const target = button.popoverTargetElement;
        if (target instanceof HTMLElement && target.matches(":popover-open")) target.focus({ preventScroll: true });
      })),
      current: () => connection === session.connection && generation === session.generation
        && root?.run_id === session.root?.run_id && !document.querySelector("dialog:modal")
        && items.every((button, i) => !button.closest("[hidden]") && button.getAttribute("aria-label") === names[i]),
    };
  }, more);
  return (order: Tool[], hidden: Tool[]) => {
    overflow = order.filter(id => hidden.includes(id));
    more.hidden = !overflow.length;
    let anchor: Element = more;
    for (const id of [...order].reverse()) {
      const button = buttons[id];
      button.classList.toggle("in-action-menu", hidden.includes(id));
      const group = id === "options" ? button.parentElement! : button;
      if (group.nextElementSibling !== anchor) anchor.before(group);
      anchor = group;
    }
  };
}
