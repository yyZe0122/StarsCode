import { pick_workspace } from "./bridge";
import type { ThreadSession } from "./session";

export function createWorkspacePicker(
  session: ThreadSession,
  button: HTMLButtonElement,
  open: (path: string) => void,
) {
  let picking = false;
  return async (event: MouseEvent) => {
    const { connection, generation } = session;
    if (!event.isTrusted || picking || connection.status !== "connected") return;
    const run = session.root?.run_id;
    const input = button.form!.querySelector("input")!;
    const before = input.value;
    const current = () => button.isConnected && input.value === before
      && session.connection === connection && session.generation === generation && session.root?.run_id === run;

    picking = true;
    button.setAttribute("aria-busy", "true");
    let path: string | null;
    try {
      path = await pick_workspace();
    } catch {
      if (current()) document.getElementById("workspace-picker-error")!.hidden = false;
      return;
    } finally {
      picking = false;
      button.removeAttribute("aria-busy");
    }
    if (path !== null && current()) open(path);
  };
}
