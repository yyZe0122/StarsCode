import { t } from "./i18n";
import { createDiagnostics } from "./diagnostics";
import { createModelPrompts } from "./model-prompts";
import { createAppearance } from "./appearance";
import { createProfiles, effects } from "./profiles";
import { createSettings } from "./settings";
import { createWorkflows } from "./workflows";
import { open_project_page } from "./bridge";
import type { createComposer } from "./composer";
import type { ThreadSession } from "./session";
import type { ConnectionState } from "./types";
import type { createWorkflowStart } from "./workflow-start";

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function createControlCenter(session: ThreadSession, composer: ReturnType<typeof createComposer>,
  starts: ReturnType<typeof createWorkflowStart>) {
  const panel = byId<HTMLDialogElement>("settings-panel");
  const nav = byId("settings-home");
  const title = byId("settings-title");
  const entry = byId("open-settings");
  const manage = byId<HTMLButtonElement>("settings-manage");
  const add = byId<HTMLButtonElement>("settings-providers");
  const profiles = createProfiles(session, composer.watchProfile);
  const workflows = createWorkflows(session, starts, close);
  const diagnostics = createDiagnostics();
  const prompts = createModelPrompts();
  byId("prompts-page").append(prompts.element);
  createAppearance(byId("appearance-page"));
  const links = composer.modelLinks;
  const models = createSettings(links, composer.refreshModels, () => show(add),
    (adding, text) => select(adding ? add : manage, text));
  let active: HTMLButtonElement | undefined;
  let connection: ConnectionState | undefined;
  let workspace = "";
  let refreshCatalog = false;
  const isModels = () => active === manage || active === add;
  const projectURL = byId("about-project-url");
  const star = byId<HTMLButtonElement>("about-star");
  const starError = byId("about-star-error");

  function select(button: HTMLButtonElement, heading: string) {
    active?.removeAttribute("aria-current");
    active = button;
    active.setAttribute("aria-current", "page");
    title.textContent = heading;
  }

  function permissions() {
    const selection = session.root?.selection;
    const text = !selection ? t("打开会话后，可查看已生效的模式与工具权限。",
      "Open a conversation to see the active mode and tool permissions.")
      : [session.caughtUp && session.connection.status === "connected" ? t("当前生效", "Currently active") : t("上次核实", "Last verified"),
        selection.effective_mode, effects(selection.effective_permission)].join(" · ");
    byId("settings-effective").textContent = text;
  }

  function leave(navigating = false) {
    // Editors are inline subpages. Let the innermost one handle its own
    // confirmation, suspension or canvas cancellation before leaving it.
    const editor = panel.querySelector<HTMLDialogElement>("dialog[open]:not(:has(dialog[open]))");
    if (editor) {
      editor.requestClose();
      if (!navigating || panel.querySelector("dialog[open]")) return false;
    }
    if (!active) return true;
    if (isModels()) models.leave();
    else if (active.id === "settings-prompts") {
      if (!prompts.canLeave()) return false;
      prompts.close();
    } else if (active.id === "settings-profiles") profiles.dismiss();
    else if (active.id === "settings-workflows") workflows.dismiss();
    else if (active.id === "settings-diagnostics") diagnostics.dismiss();
    byId(active.getAttribute("aria-controls")!).hidden = true;
    active.removeAttribute("aria-current");
    active = undefined;
    return true;
  }

  function close() {
    if (!panel.open || !leave()) return;
    panel.close();
    if (refreshCatalog) composer.refreshModels();
    refreshCatalog = false;
    if (document.activeElement === document.body) {
      const retry = byId("retry");
      (retry.hidden ? entry : retry).focus();
    }
  }

  function show(button: HTMLButtonElement) {
    if (button.disabled) return;
    if (isModels() && (button === add || button === manage)) return models.open(button === add);
    if (active === button || !leave(true)) return;
    select(button, button.textContent!.trim());
    if (!panel.open) panel.showModal();
    title.focus();
    if (isModels()) {
      refreshCatalog = true;
      models.open(button === add);
      return;
    }
    const page = byId(button.getAttribute("aria-controls")!);
    page.hidden = false;
    page.scrollTop = 0;
    switch (button.id) {
      case "settings-profiles": profiles.open(); break;
      case "settings-workflows": workflows.open(); break;
      case "settings-diagnostics": diagnostics.open(); break;
      case "settings-prompts": prompts.open(session.connection, session.workspace); break;
      case "settings-permissions": permissions(); break;
      case "settings-about":
        starError.hidden = true;
        projectURL.focus();
        break;
    }
  }

  entry.onclick = () => show(manage.disabled ? byId("settings-appearance") : manage);
  byId("open-profiles").onclick = byId("settings-ceiling").onclick = () => show(byId("settings-profiles"));
  byId("open-workflows").onclick = () => show(byId("settings-workflows"));
  diagnostics.trigger.onclick = () => {
    byId("details").hidePopover();
    byId("connection").focus();
    show(byId("settings-diagnostics"));
  };
  links.add.onclick = links.navigate(() => show(add));
  links.manage.onclick = links.navigate(() => show(manage));
  nav.querySelectorAll("button").forEach(button => {
    button.onclick = event => { if (event.detail <= 1) show(button); };
  });
  nav.onkeydown = event => {
    if (!(event.target instanceof HTMLButtonElement) || event.isComposing) return;
    const buttons = Array.from(nav.querySelectorAll<HTMLButtonElement>("button:enabled"));
    const index = buttons.indexOf(event.target);
    const next = event.key === "ArrowDown" ? (index + 1) % buttons.length
      : event.key === "ArrowUp" ? (index + buttons.length - 1) % buttons.length
      : event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 : -1;
    if (next < 0) return;
    event.preventDefault();
    buttons[next].focus();
  };
  byId("settings-dismiss").onclick = byId("settings-close").onclick = close;
  panel.onkeydown = event => {
    if (event.key === "Escape" && (event.isComposing || event.keyCode === 229 || event.repeat)) event.preventDefault();
    if (event.key === "Enter" && event.repeat && event.target instanceof HTMLButtonElement) event.preventDefault();
  };
  panel.oncancel = event => {
    if (event.target !== panel) return;
    event.preventDefault();
    close();
  };
  star.onclick = async event => {
    if (!event.isTrusted || event.detail > 1 || star.disabled || active?.id !== "settings-about") return;
    starError.hidden = true;
    star.disabled = true;
    try {
      await open_project_page();
    } catch {
      if (active?.id === "settings-about") starError.hidden = false;
    } finally {
      star.disabled = false;
    }
  };
  projectURL.onfocus = () => window.getSelection()?.selectAllChildren(projectURL);
  window.addEventListener("pagehide", () => {
    if (active?.id === "settings-prompts") prompts.close();
    if (active?.id === "settings-diagnostics") diagnostics.dismiss();
  });

  return function update() {
    const changed = connection !== session.connection;
    const moved = workspace !== session.workspace;
    workspace = session.workspace;
    connection = session.connection;
    if (changed) {
      if (connection.status === "closed" && active?.id === "settings-diagnostics") close();
      diagnostics.connectionChanged(connection);
      models.update(connection);
    }
    profiles.update();
    workflows.update();
    if (active?.id === "settings-permissions") permissions();
    if ((changed || moved) && active?.id === "settings-prompts") prompts.update(connection, workspace);
  };
}
