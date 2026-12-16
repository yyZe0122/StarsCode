import { canConfigureACP, pick_path, type PathKind } from "./bridge";
import { t } from "./i18n";
import { element } from "./turn";
import type { Negotiated } from "./types";

type Field = HTMLInputElement | HTMLTextAreaElement;
type Connection = () => Negotiated | undefined;

const actions = {
  program: t("选择程序…", "Choose program…"),
  acp_argument: t("选择文件…", "Choose file…"),
  image_export: t("选择另存位置…", "Choose destination…"),
};

// Native code owns the window-wide dialog lock. An edit anywhere in the
// owning draft retires this choice, even if the value is later restored.
export function pathButton(field: Field, kind: PathKind, connection: Connection, receive: (path?: string) => void) {
  const button = element("button", actions[kind], "quiet path-picker");
  button.type = "button";
  button.setAttribute("aria-haspopup", "dialog");
  button.onclick = async event => {
    if (!event.isTrusted || event.detail > 1 || button.hasAttribute("aria-busy")) return;
    const ack = connection();
    if (!ack) return;
    const before = field.value;
    const draft = field.closest("dialog")!;
    let edited = false;
    const retire = () => { edited = true; };
    const current = () => !edited && !document.hidden && draft.open && button.isConnected && field.isConnected
      && !button.closest("[hidden], [inert], details:not([open])") && !button.matches(":disabled")
      && !field.matches(":disabled") && !field.readOnly && field.value === before && connection() === ack;
    if (!current()) return;
    draft.addEventListener("input", retire, true);
    draft.addEventListener("close", retire);
    button.setAttribute("aria-busy", "true");
    let path: string | null | undefined;
    try {
      path = await pick_path({ kind });
    } catch {
      // Neither OS error text nor the proposed path belongs in diagnostics.
      path = undefined;
    } finally {
      button.removeAttribute("aria-busy");
      draft.removeEventListener("input", retire, true);
      draft.removeEventListener("close", retire);
    }
    if (path !== null && current()) receive(path);
  };
  return button;
}

export function filePicker(field: Field, connection: Connection, source: "official" | "acp") {
  const kind = field instanceof HTMLTextAreaElement ? "acp_argument" : "program";
  const status = element("p", "", "path-status");
  status.setAttribute("role", "status");
  function available() {
    const ack = connection();
    if (source === "acp") return canConfigureACP(ack) ? ack : undefined;
    return ack?.major === 1 && ack.minor === 7 && ack.capabilities.includes("config_manage")
      && ack.capabilities.includes("official_local_auth") ? ack : undefined;
  }
  const button = pathButton(field, kind, available, path => {
    if (!path) {
      status.textContent = kind === "program"
        ? t("无法选择程序，请选择本机 .exe 或手动输入。", "Couldn’t select a program. Choose a local .exe or enter it manually.")
        : t("无法选择文件，请重试或手动输入参数。", "Couldn’t select a file. Try again or enter the argument manually.");
      return;
    }
    status.textContent = "";
    if (field.value !== path) {
      field.value = path;
      // Use the normal dirty/trust reset without triggering a discovery change.
      field.dispatchEvent(new Event("input", { bubbles: true }));
    }
    field.focus();
  });
  field.addEventListener("input", () => { status.textContent = ""; });
  return { button, status, sync() { button.disabled = !available(); } };
}
