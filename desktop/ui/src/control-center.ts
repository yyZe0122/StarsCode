import { t } from "./i18n";
import { createDiagnostics } from "./diagnostics";
import { createModelPrompts } from "./model-prompts";
import { createAppearance } from "./appearance";
import { createWorkbenchPreferences } from "./preference-page";
import type { Panels } from "./workbench-preferences";
import { permissionNames } from "./profile-presets";
import { createSettingsSaves, type SettingsSaves } from "./settings-autosave";
import { editConnection, retainedEdits } from "./edit-queue";
import { completedConflict, editReceipt, readConfigReceipt } from "./edit-receipt";
import { bindContextMenu, controlItem, copyItem } from "./context-menu";
import { supportsMethod } from "./protocol-helpers";
import { createSettings } from "./settings";
import { modelActions, modelClose } from "./choice";
import { registerModelCreator, registerModelPromptEditor } from "./model-choice";
import { element, permissionSummary } from "./turn";
import { createAbout } from "./about";
import { createMCPSettings } from "./mcp-settings";
import { createSessionActions } from "./session-actions";
import type { createComposer } from "./composer";
import type { ProviderRepair } from "./model-picker";
import type { ThreadSession } from "./session";
import type { ConnectionState } from "./types";

function byId<T extends HTMLElement = HTMLElement>(id: string) {
  return document.getElementById(id) as T;
}

export function createControlCenter(session: ThreadSession, composer: ReturnType<typeof createComposer>,
  manageProfiles: () => void, pickWorkspace: (event: Event) => void, panels?: Panels) {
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
  const promptPage = byId("prompts-page");
  const saves: SettingsSaves = createSettingsSaves(() => promptPage.hidden ? undefined : prompts.badge());
  const bindings = byId<HTMLButtonElement>("settings-edit-bindings");
  const refreshTaskTabs = composer.attachDefaults(panel, after => close(false, after));
  const prompts = createModelPrompts(saves);
  const promptButton = byId<HTMLButtonElement>("settings-prompts");
  promptPage.append(prompts.element);
  let temporary = false;
  const appearance = createAppearance(byId("appearance-page"), error => {
    if (panel.open && active?.id === "settings-appearance" && !saves.blocked()) saves.status(error);
  }, session.notifications?.settings, () => temporary);
  const preferences = panels && createWorkbenchPreferences(session, panels);
  const links = composer.modelLinks;
  const models = createSettings(links, composer.refreshModels, () => show(manage),
    (text, assigned) => select(assigned ? bindings : manage, text), () => session.workspace, saves,
    event => close(false, () => pickWorkspace(event)), finishAddition, (selection, revision) => {
      show(promptButton);
      if (active === promptButton) prompts.selectModel(selection, revision);
    });
  const mcp = createMCPSettings(byId("settings-mcp-root"),
    () => session.connection.status === "connected" ? session.connection.negotiated : undefined,
    () => session.workspace, composer.refreshModels);
  let active: HTMLButtonElement | undefined;
  let connection: ConnectionState | undefined;
  let workspace = "";
  let returnToSource: ((model?: string) => void) | undefined;
  const isModels = () => active === manage || active === bindings;
  const openAbout = createAbout(byId("about-page"));
  const draftRows = new Map<string, HTMLElement>();

  function select(button: HTMLButtonElement, heading: string) {
    active?.removeAttribute("aria-current");
    active = button;
    active.setAttribute("aria-current", "page");
    panel.classList.toggle("agent-defaults", button === bindings);
    if (button === bindings) refreshTaskTabs();
    title.textContent = heading;
  }

  function drafts() {
    const root = byId("settings-drafts-page");
    root.replaceChildren();
    draftRows.clear();
    const entries = retainedEdits();
    if (!entries.length) root.append(element("p", t("没有未生效的草稿。", "No unapplied drafts.")));
    for (const item of entries) {
      const row = element("section", "", "settings-retained");
      draftRows.set(item.key, row);
      const owner = session.connection;
      const actions = [copyItem(t("复制保留原因", "Copy reason"), item.reason)];
      if (item.ticket) actions.push(copyItem(t("复制请求编号", "Copy request ID"), item.ticket));
      const remove = element("button", t("放弃此稿", "Discard this draft"), "danger-outline");
      remove.disabled = item.locked;
      const discard = (event: MouseEvent | KeyboardEvent) => {
        if (!event.isTrusted || event.detail > 1) return;
        item.discard();
        drafts();
      };
      remove.onclick = discard;
      if (!item.locked) actions.push({ ...controlItem(remove, undefined, discard), separator: true, danger: true });
      row.append(element("strong", item.location), element("p", item.reason), remove);
      const verify = item.verify;
      if (verify) {
        const check = element("button", t("核实原回执", "Check original receipt"));
        check.disabled = owner.status !== "connected" || !supportsMethod(owner.negotiated, "config_get");
        const confirm = (event: MouseEvent | KeyboardEvent) => {
          if (!event.isTrusted || event.detail > 1 || owner !== session.connection) return;
          check.disabled = true;
          verify(async (ctx, ticket, target) => {
            const reply = await editReceipt(ticket);
            const current = reply?.config && await readConfigReceipt(reply.config, target);
            if (owner !== session.connection) return;
            if (reply?.error) ctx.fail(t("原请求未生效。请修正或放弃此稿。", "Request rejected. Correct or discard this draft."));
            else if (current === "conflict") ctx.fail(completedConflict);
            else if (current) ctx.applied(current.saved_revision);
            else ctx.unknown(t("无法核实原回执与对应配置版本。", "Could not verify the original receipt and settings revision."));
            window.setTimeout(() => { if (active?.id === "settings-drafts") drafts(); }, 0);
          });
        };
        check.onclick = confirm;
        actions.unshift(controlItem(check, undefined, confirm));
        row.append(check);
      }
      if (item.locked) row.tabIndex = 0;
      bindContextMenu(row, () => ({ items: actions, current: () => panel.open && owner === session.connection
        && active?.id === "settings-drafts" && root.contains(row) }));
      root.append(row);
    }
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
      (retry.hidden ? entry.closest("[hidden]") ? byId("expand") : entry : retry).focus();
    }
  }

  function finishAddition(current: () => boolean) {
    if (!current() || !isModels() || saves.beforeLeave(() => finishAddition(current))) return;
    close(false, links.focus);
  }

  function show(button: HTMLButtonElement, shortcut?: (() => boolean) | ProviderRepair, confirmed = false) {
    if (shortcut && !(typeof shortcut === "function" ? shortcut() : shortcut.current())) return;
    if (button.disabled || returnToSource || saves.beforeLeave(() => show(button, shortcut, confirmed))) return;
    if (models.writing() || mcp.writing()) return;
    if (!confirmed && isModels() && models.protect(() => show(button, shortcut, true))) return;
    if (isModels() && (button === manage || button === bindings)) return models.open(typeof shortcut === "function", shortcut, button === bindings);
    if (active === button || !leave(true)) return;
    if (button !== promptButton) saves.status();
    select(button, button.textContent!.trim());
    if (!panel.open) panel.showModal();
    title.focus();
    if (isModels()) {
      models.open(typeof shortcut === "function", shortcut, button === bindings);
      return;
    }
    const page = byId(button.getAttribute("aria-controls")!);
    page.hidden = false;
    page.scrollTop = 0;
    switch (button.id) {
      case "settings-drafts": drafts(); break;
      case "settings-workbench": preferences!.show(); break;
      case "settings-diagnostics": diagnostics.open(); break;
      case "settings-prompts": prompts.open(session.connection, session.workspace); break;
      case "settings-permissions": permissions(); mcp.open(); break;
      case "settings-archived": archived.open(); break;
      case "settings-about": openAbout(); break;
    }
  }

  function fromModelChoice(label: string, done: (model?: string) => void) {
    // Keep a source inside Settings (e.g. model prompts) mounted and retain
    // its draft. Other editors remain in their own dialog underneath.
    const previous = active;
    const heading = title.textContent!;
    const closeLabel = closeButton.title;
    closeButton.title = label;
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
      else if (active === promptButton && active !== previous) {
        prompts.close(true);
        promptPage.hidden = true;
      }
      active?.removeAttribute("aria-current");
      active = undefined;
      if (previous) {
        select(previous, heading);
        byId(previous.getAttribute("aria-controls")!).hidden = false;
        if (previous === promptButton) saves.status();
      } else if (panel.open) panel.close();
      done(model);
    };
    returnToSource = finish;
    return finish;
  }

  registerModelPromptEditor(request => {
    const owner = session.connection, path = session.workspace;
    const current = () => owner === session.connection && owner.status === "connected" && owner.negotiated === request.ack
      && path === session.workspace && supportsMethod(request.ack, "model_rule_save") && request.current();
    if (!current() || saves.pending() || saves.blocked()) return;
    if (active === promptButton && prompts.element.contains(request.trigger)) {
      prompts.selectModel(request.selection, request.revision);
      return;
    }
    if (panel.open || returnToSource) return;
    const parent = request.trigger.closest<HTMLElement>(":popover-open");
    fromModelChoice(t("返回模型选择入口", "Back to model selector"), () => {
      if (!current()) return;
      if (parent?.isConnected && !parent.matches(":popover-open")) parent.showPopover();
      request.trigger.focus({ preventScroll: true });
    });
    select(promptButton, promptButton.textContent!.trim());
    promptPage.hidden = false;
    promptPage.scrollTop = 0;
    title.focus();
    prompts.open(owner, path, { ...request, current });
  });

  registerModelCreator(request => {
    if (returnToSource || isModels() || saves.pending() || saves.blocked() || !request.current()) return request.onCancel();
    const finish = fromModelChoice(t("关闭添加模型", "Close model creation"), model => {
      if (model && request.current()) request.onSaved(model);
      else request.onCancel();
    });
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
  links.add.onclick = links.navigate(current => show(manage, current));
  links.manage.onclick = links.navigate(() => show(manage));
  links.locate = target => { if (!panel.open && !saves.blocked()) show(manage, target); };
  nav.querySelectorAll("button").forEach(button => {
    if (!button.title) button.title = button.textContent!.trim();
    button.onclick = event => { if (event.detail <= 1) show(button); };
  });
  nav.onkeydown = event => {
    if (!(event.target instanceof HTMLButtonElement) || event.isComposing) return;
    const buttons = Array.from(nav.querySelectorAll<HTMLButtonElement>("button:enabled:not([hidden])"));
    const index = buttons.indexOf(event.target);
    if (index < 0) return;
    const next = event.key === "ArrowDown" ? (index + 1) % buttons.length
      : event.key === "ArrowUp" ? (index + buttons.length - 1) % buttons.length
      : event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 : -1;
    if (next < 0) return;
    event.preventDefault();
    buttons[next].focus();
  };
  byId("settings-dismiss").onclick = closeButton.onclick = event => { if (event.detail <= 1) close(); };
  // A drag from the editor or a light-dismiss of another layer must not
  // propagate to the settings backdrop. Require the same primary pointer.
  let backdropPointer: PointerEvent | undefined;
  function backdrop(event: PointerEvent) {
    if (event.target !== panel || !event.isPrimary || event.button !== 0 || panel.querySelector("dialog[open], :popover-open")) return false;
    const { left, right, top, bottom } = panel.getBoundingClientRect();
    return event.clientX < left || event.clientX >= right || event.clientY < top || event.clientY >= bottom;
  }
  panel.addEventListener("pointerdown", event => {
    backdropPointer = backdrop(event) ? event : undefined;
  }, true);
  panel.addEventListener("pointercancel", () => { backdropPointer = undefined; });
  panel.addEventListener("pointerup", event => {
    const start = backdropPointer;
    backdropPointer = undefined;
    if (start?.pointerId === event.pointerId && backdrop(event)
      && Math.hypot(event.clientX - start.clientX, event.clientY - start.clientY) <= 5) close();
  });
  // Manual ACP checks can change attachment limits without a config edit.
  panel.onclose = () => {
    if (panel.open) return;
    if (active === promptButton) returnToSource?.();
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
    if (panel.querySelector(":popover-open, dialog:modal")) return;
    // Inline editors use show() and do not receive a native Escape cancel.
    const child = panel.querySelector<HTMLDialogElement>("dialog[open]:not(:has(dialog[open]))");
    if (child) return child.requestClose();
    if (isModels() && models.goBack(true)) return;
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
    if (changed || moved || !prompts.currentSource()) returnToSource?.();
    if (changed) {
      // A disconnect must not make a temporary window start saving preferences.
      if (connection.status === "connected") temporary = connection.negotiated.mode === "ephemeral";
      preferences?.sync();
      editConnection(connection.status === "connected" ? connection.negotiated.mode : undefined);
      if (connection.status === "closed" && active?.id === "settings-diagnostics") close();
      diagnostics.connectionChanged(connection);
      models.update(connection);
    } else if (moved) models.workspaceChanged();
    if (changed && active?.id === "settings-drafts") drafts();
    if (active?.id === "settings-permissions") {
      permissions();
      if (changed || moved) mcp.update();
    }
    if (active === archived.entry && (changed || moved)) archived.open();
    if ((changed || moved) && active?.id === "settings-prompts") prompts.update(connection, workspace);
  }
  return Object.assign(update, {
    appearance, preferences, show,
    locateDraft(key?: string) {
      if (key && !retainedEdits().some(item => item.key === key)) return false;
      show(byId("settings-drafts"));
      if (active?.id !== "settings-drafts") return false;
      if (!key) return true;
      const row = draftRows.get(key);
      if (!row) return false;
      if (row.tabIndex < 0) row.tabIndex = -1;
      row.focus();
      return true;
    },
    canNavigate: () => !returnToSource,
    toWorkbench(run: () => void) {
      if (returnToSource) return;
      if (panel.open) close(false, run);
      else run();
    },
  });
}
