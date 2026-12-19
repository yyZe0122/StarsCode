import { t } from "./i18n";
import { createDiagnostics } from "./diagnostics";
import { createModelPrompts } from "./model-prompts";
import { createAppearance } from "./appearance";
import { permissionNames } from "./profile-presets";
import { createSettingsSaves } from "./settings-autosave";
import { createSettings } from "./settings";
import { modelActions, modelClose } from "./choice";
import { registerModelCreator } from "./model-choice";
import { element, permissionSummary } from "./turn";
import { createAbout } from "./about";
import { createMCPSettings } from "./mcp-settings";
import { createSessionActions } from "./session-actions";
import type { createComposer } from "./composer";
import type { ThreadSession } from "./session";
import type { ConnectionState } from "./types";

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function createControlCenter(session: ThreadSession, composer: ReturnType<typeof createComposer>,
  manageProfiles: () => void) {
  const panel = byId<HTMLDialogElement>("settings-panel");
  const nav = byId("settings-home");
  const { archived } = createSessionActions(session);
  byId("settings-permissions").after(archived.entry);
  byId("settings-content").prepend(archived.page);
  const title = byId("settings-title");
  const closeButton = byId<HTMLButtonElement>("settings-close");
  const entry = byId("open-settings");
  const manage = byId<HTMLButtonElement>("settings-manage");
  const diagnostics = createDiagnostics(session);
  const saves = createSettingsSaves();
  const bindings = byId<HTMLButtonElement>("settings-edit-bindings");
  const prompts = createModelPrompts(saves);
  byId("prompts-page").append(prompts.element);
  const appearance = createAppearance(byId("appearance-page"), error => {
    if (panel.open && active?.id === "settings-appearance" && !saves.blocked()) saves.status(error);
  });
  const links = composer.modelLinks;
  const models = createSettings(links, composer.refreshModels, () => show(manage),
    (text, assigned) => select(assigned ? bindings : manage, text), () => session.workspace, saves);
  const mcp = createMCPSettings(byId("settings-mcp-root"),
    () => session.connection.status === "connected" ? session.connection.negotiated : undefined,
    () => session.workspace, composer.refreshModels);
  let active: HTMLButtonElement | undefined;
  let connection: ConnectionState | undefined;
  let workspace = "";
  let returnToSource: ((model?: string) => void) | undefined;
  const isModels = () => active === manage || active === bindings;
  const openAbout = createAbout(byId("about-page"));

  function select(button: HTMLButtonElement, heading: string) {
    active?.removeAttribute("aria-current");
    active = button;
    active.setAttribute("aria-current", "page");
    title.textContent = heading;
  }

  function permissions() {
    const root = session.root;
    const selection = root?.tree_id === session.selectedTree ? root.selection : undefined;
    const current = root?.state === "running" && !session.loading && session.caughtUp;
    const summary = byId("settings-effective");
    const text = selection
      ? [current ? t("当前生效", "Currently active") : t("上次核实", "Last verified"), selection.effective_mode === "plan" ? t("只读", "Read only") : t("执行", "Execute"),
        selection.model, permissionSummary(selection.permission_rules)].join(" · ")
      : t("打开会话后可查看该轮次的工具权限。", "Open a conversation to see its tool permissions.");
    if (summary.textContent !== text) summary.textContent = text;
    summary.title = selection?.permission_rules.sha256 ?? "";
    const list = byId("settings-tools");
    list.hidden = !selection;
    if (selection && list.dataset.mask !== String(selection.effective_permission)) {
      list.dataset.mask = String(selection.effective_permission);
      const { file_write, shell, mcp, task } = permissionNames;
      list.replaceChildren(...[file_write, shell, mcp, task].map((name, index) => {
        const allowed = !!(selection.effective_permission & (1 << index));
        const row = element("li", name);
        row.append(element("span", allowed ? t("已启用", "Enabled") : t("禁用", "Disabled"), allowed ? "allowed" : ""));
        return row;
      }));
    }
    byId<HTMLButtonElement>("settings-agent-access").disabled = manage.disabled;
  }

  function leave(navigating: boolean) {
    // Editors are inline subpages. Let the innermost one handle its own
    // confirmation, suspension or canvas cancellation before leaving it.
    const editor = panel.querySelector<HTMLDialogElement>("dialog[open]:not(:has(dialog[open]))");
    if (editor) {
      editor.requestClose();
      if (!navigating || panel.querySelector("dialog[open]")) return false;
    }
    if (!active) return true;
    if (isModels()) models.leave(navigating);
    else if (active.id === "settings-prompts" && !prompts.close()) return false;
    else if (active.id === "settings-permissions" && !mcp.close()) return false;
    else if (active.id === "settings-diagnostics") diagnostics.dismiss();
    byId(active.getAttribute("aria-controls")!).hidden = true;
    if (active === archived.entry) archived.close();
    active.removeAttribute("aria-current");
    active = undefined;
    return true;
  }

  function close(confirmed = false, after?: () => void) {
    if (saves.beforeLeave(() => close(confirmed, after)) || models.writing() || mcp.writing()) return;
    if (!confirmed && isModels() && models.protect(() => close(true, after))) return;
    if (returnToSource) return returnToSource();
    if (!panel.open || !leave(false)) return;
    models.closed();
    panel.close();
    if (after) return after();
    if (document.activeElement === document.body) {
      const retry = byId("retry");
      (retry.hidden ? entry : retry).focus();
    }
  }

  function show(button: HTMLButtonElement, shortcut = false, confirmed = false) {
    if (button.disabled || returnToSource || saves.beforeLeave(() => show(button, shortcut, confirmed))) return;
    if (models.writing() || mcp.writing()) return;
    if (!confirmed && isModels() && models.protect(() => show(button, shortcut, true))) return;
    if (isModels() && (button === manage || button === bindings)) return models.open(shortcut, shortcut, button === bindings);
    if (active === button || !leave(true)) return;
    saves.status();
    select(button, button.textContent!.trim());
    if (!panel.open) panel.showModal();
    title.focus();
    if (isModels()) {
      models.open(shortcut, shortcut, button === bindings);
      return;
    }
    const page = byId(button.getAttribute("aria-controls")!);
    page.hidden = false;
    page.scrollTop = 0;
    switch (button.id) {
      case "settings-diagnostics": diagnostics.open(); break;
      case "settings-prompts": prompts.open(session.connection, session.workspace); break;
      case "settings-permissions": permissions(); mcp.open(); break;
      case "settings-archived": archived.open(); break;
      case "settings-about": openAbout(); break;
    }
  }

  registerModelCreator(request => {
    if (returnToSource || isModels() || saves.pending() || saves.blocked() || !request.current()) return request.onCancel();
    // Keep a source inside Settings (e.g. model prompts) mounted and retain
    // its draft. Other editors remain in their own dialog underneath.
    const previous = active;
    const heading = title.textContent!;
    const closeLabel = closeButton.title;
    closeButton.title = t("关闭添加模型", "Close model creation");
    closeButton.setAttribute("aria-label", closeButton.title);
    if (previous) byId(previous.getAttribute("aria-controls")!).hidden = true;
    if (!panel.open) panel.showModal();
    nav.inert = true;
    const finish = (model?: string) => {
      if (returnToSource !== finish) return;
      returnToSource = undefined;
      closeButton.title = closeLabel;
      closeButton.setAttribute("aria-label", closeLabel);
      nav.inert = false;
      if (isModels()) models.leave();
      active?.removeAttribute("aria-current");
      active = undefined;
      if (previous) {
        select(previous, heading);
        byId(previous.getAttribute("aria-controls")!).hidden = false;
      } else panel.close();
      if (model && request.current()) request.onSaved(model);
      else request.onCancel();
    };
    returnToSource = finish;
    if (!models.create(request, finish)) {
      finish();
      const notice = element("dialog", "", "settings-conflict");
      const dismiss = () => notice.close();
      const header = element("div", "", "model-header");
      header.append(element("h3", t("添加模型", "Add model")), modelClose(dismiss));
      notice.append(header, element("p", t("请先在设置中处理在途操作或待核实的回执，再添加模型。",
        "Finish the pending action or verify the receipt in Settings before adding a model.")), modelActions(dismiss));
      notice.onclose = () => notice.remove();
      document.body.append(notice);
      notice.showModal();
    }
  });

  entry.onclick = () => show(manage.disabled ? byId("settings-appearance") : manage);
  byId("settings-agent-access").onclick = () => show(manage);
  byId("settings-ceiling").onclick = () => {
    close();
    if (!panel.open) manageProfiles();
  };
  diagnostics.trigger.onclick = () => {
    byId("details").hidePopover();
    byId("connection").focus();
    show(byId("settings-diagnostics"));
  };
  links.add.onclick = links.navigate(() => show(manage, true));
  links.manage.onclick = links.navigate(() => show(manage));
  nav.querySelectorAll("button").forEach(button => {
    if (!button.title) button.title = button.textContent!.trim();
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
  byId("settings-dismiss").onclick = closeButton.onclick = event => { if (event.detail <= 1) close(); };
  // Manual ACP checks can change attachment limits without a config edit.
  panel.onclose = () => {
    if (panel.open) return;
    models.closed();
    composer.update();
  };
  panel.onkeydown = event => {
    if (event.key === "Escape" && (event.isComposing || event.keyCode === 229 || event.repeat)) event.preventDefault();
    if (event.key === "Enter" && event.repeat && event.target instanceof HTMLButtonElement) event.preventDefault();
  };
  panel.oncancel = event => {
    if (event.target !== panel) return;
    event.preventDefault();
    if (isModels() && !panel.querySelector("dialog[open]") && models.goBack(true)) return;
    close();
  };
  window.addEventListener("pagehide", () => {
    if (active?.id === "settings-prompts") prompts.close();
    if (active?.id === "settings-permissions") mcp.close();
    if (active?.id === "settings-diagnostics") diagnostics.dismiss();
  });

  function update() {
    const changed = connection !== session.connection;
    const moved = workspace !== session.workspace;
    workspace = session.workspace;
    connection = session.connection;
    if (changed || moved) returnToSource?.();
    if (changed) {
      if (connection.status === "closed" && active?.id === "settings-diagnostics") close();
      diagnostics.connectionChanged(connection);
      models.update(connection);
    } else if (moved) models.workspaceChanged();
    if (active?.id === "settings-permissions") {
      permissions();
      if (changed || moved) mcp.update();
    }
    if (active === archived.entry && (changed || moved)) archived.open();
    if ((changed || moved) && active?.id === "settings-prompts") prompts.update(connection, workspace);
  }
  return Object.assign(update, {
    appearance, show,
    canNavigate: () => !returnToSource,
    toWorkbench(run: () => void) {
      if (returnToSource) return;
      if (panel.open) close(false, run);
      else run();
    },
  });
}
