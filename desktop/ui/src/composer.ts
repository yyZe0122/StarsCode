import { createRoleChoice, type RoleDraft } from "./role-choice";
import { agentNames, driverAgent, markModel } from "./agent-mark";
import { t } from "./i18n";
import { cancel_run, get_turn_handoff, requiresTurnTicket, start_turn } from "./bridge";
import { afterRefusal, confirmation, confirmedFailure, nextPreparation, observeReceipt, type Attempt, type PreparedTransfer } from "./handoff-recovery";
import { importStatus } from "./handoff-import";
import { supportsShared } from "./shared-wire";
import { maxHandoffBytes, maxInputBytes, supportsVideoInput, videoMime } from "./types";
import { createHandoff, prepareTransfer, transferTarget } from "./handoff";
import { hasInputHistory } from "./history";
import { createMediaPicker, mediaFailure, mediaProblem, stageMedia, uncertainWrites } from "./media-input";
import { catalogModel, sameModel, sources, type TurnModel } from "./model-candidates";
import { admission, createModelPicker } from "./model-picker";
import { createProfilePicker } from "./profile-picker";
import { createProfileReader, profileProblem, profileRejected } from "./profiles";
import type { ThreadSession } from "./session";
import { createSteering } from "./steering";
import { antigravityProblem, automaticStarHint, choices, currentProfile, element, modelHint, nextTurn, writeError, type Draft, type Field, type HandoffRequest } from "./turn";
import type { BridgeError, Negotiated, RootView, RunParams, StartTurnParams, TreeEvent } from "./types";
import "./composer.css";

// A terminal event can precede a cancellation receipt. Keep its request ID
// available for verification even after the running controls disappear.
type ComposerDraft = Draft & RoleDraft & {
  picked?: { edit: { value: string }; configured: boolean };
  cancelNotice?: string;
  checkingModel?: boolean;
  preparingHandoff?: boolean;
  inherited?: TurnModel;
  readOnlyReason?: string;
  attempt?: Attempt & {
    ack: Negotiated; instance: string; generation: number; catalog: number; revision: number | undefined;
    edits: Draft["edits"]; picked: ComposerDraft["picked"]; effort: Draft["effort"];
  };
};

function icon(path: string) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const shape = document.createElementNS(svg.namespaceURI, "path");
  shape.setAttribute("d", path);
  svg.append(shape);
  return svg;
}

function select(...values: string[]) {
  const menu = element("select");
  menu.append(new Option(t("不指定", "Unspecified"), ""), ...values.map((value) => new Option(value, value)));
  return menu;
}

function field(placeholder: string) {
  const input = element("input");
  input.placeholder = placeholder;
  input.autocomplete = "off";
  input.spellcheck = false;
  return input;
}

function show(node: HTMLElement, text: string) {
  if (node.textContent !== text) node.textContent = text;
  node.hidden = !text;
}

export function createComposer(session: ThreadSession, workflowRecords: HTMLButtonElement, mediaRecords: HTMLButtonElement) {
  const panel = element("section", "", "composer");
  panel.setAttribute("aria-label", t("轮次控制", "Turn controls"));
  const last = element("details", "", "last");
  const receipt = element("summary", t("最近一次发送回执", "Last send receipt"));
  const sentIds = element("p", "", "hint");
  const sent = element("p", "", "sent");
  last.append(receipt, sentIds, sent);

  const models = element("div", "", "model-choice");
  const active = element("p", "", "hint");
  const planned = element("p");
  const restore = element("button", t("撤销换模", "Undo model change"), "quiet restore-model");
  const manual = element("button", "", "quiet access");
  const permission = element("span");
  manual.append(icon("M12 2 4 5v6c0 5 4 9 8 11 4-2 8-6 8-11V5z M9 12l2 2 4-4"), permission);
  const settings = element("section", "", "turn-settings");
  settings.id = "turn-settings";
  settings.popover = "auto";
  settings.tabIndex = -1;
  settings.setAttribute("aria-label", t("模式、恒星与完整绑定", "Mode, star and full binding"));
  manual.popoverTargetElement = settings;
  manual.setAttribute("aria-controls", settings.id);
  const note = element("p", "", "hint");
  const fields = element("div", "", "choices");
  const reset = element("button", t("清除选择", "Clear selection"), "quiet");
  const labels = { driver: t("后端", "Driver"), model: t("完整模型引用", "Full model reference"), mode: t("请求模式", "Requested mode"), provider: t("实例 ID 校验", "Verify instance ID"), role: t("根任务职责", "Root task role") };
  const input = element("textarea");
  input.id = "draft";
  input.rows = 2;
  input.autocomplete = "off";
  input.setAttribute("aria-keyshortcuts", "Control+Enter");
  const controls = {
    input, driver: select("native", "codex", "claude", "acp"), model: field("provider/model"),
    mode: select("agent", "plan"), provider: field(t("可选，核对模型前缀", "Optional, check the model prefix")),
  };
  const roleField = element("div", "", "root-role");
  const roleSlot = element("div");
  roleField.append(element("strong", labels.role), roleSlot);
  const advanced = element("details", "", "manual-binding");
  advanced.append(element("summary", t("高级 · 手填模型绑定", "Advanced · Enter model binding")));
  const advancedFields = element("div", "", "choices");
  advanced.append(advancedFields);
  const antigravity = new Option("antigravity · Gemini", "antigravity");
  controls.driver.add(antigravity);
  controls.mode.setAttribute("aria-label", t("下一轮请求模式", "Requested mode for next turn"));
  controls.mode.title = t("下一轮请求模式", "Requested mode for next turn");
  for (const key of ["mode", "driver", "provider", "model"] as const) {
    const label = element("label", labels[key]);
    label.append(controls[key]);
    (key === "mode" ? fields : advancedFields).append(label);
  }
  fields.append(roleField, advanced);
  const caption = element("div", "", "line");
  const heading = element("h3", t("模式与绑定", "Mode and binding"));
  const done = element("button", t("完成", "Done"), "quiet");
  done.onclick = () => {
    settings.hidePopover();
    manual.focus();
  };
  caption.append(heading, done);
  const roleActions = element("div", "", "line role-actions");
  settings.append(caption, active, planned, roleActions, fields, note, last);

  function showSettings(open: boolean) {
    if (open) {
      if (!settings.matches(":popover-open")) settings.showPopover();
      settings.scrollTop = 0;
    } else if (settings.matches(":popover-open")) settings.hidePopover();
  }
  // Keep the local template receipt even if a later connection lacks turn_effort.
  const profiledTrees = new Set<string>();
  const picker = createModelPicker(session, () => draft, profiledTrees, input, ({ driver, model, provider, effort }, item) => {
    delete draft.effort;
    draft.edits.driver = { value: driver };
    draft.edits.model = { value: model };
    draft.picked = { edit: draft.edits.model, configured: item.configured !== false };
    draft.edits.provider = { value: provider };
    if (effort) {
      draft.effort = { driver, model, value: effort };
      rememberOptions(driver, model, item.efforts ?? []);
    }
    edited();
  }, () => {
    showSettings(true);
    settings.focus();
  }, () => main?.binding, () => {
    delete draft.effort;
    edited();
  }, message => {
    if (draft.unresolvedAt === undefined) draft.error = message;
    update();
  });
  picker.trigger.onclick = () => {
    showSettings(false);
    if (main?.message) refreshMain(true);
  };
  const roles = createProfilePicker(session, panel, () => draft, edited, watchProfile, manual);
  roles.trigger.onclick = () => {
    if (picker.menu.matches(":popover-open")) picker.menu.hidePopover();
    if (draft.effort || choices.some(key => draft.edits[key])) {
      showSettings(true);
      heading.textContent = t("选用恒星前请先清除选择", "Clear your selection before choosing a star");
      reset.focus();
      return;
    }
    showSettings(false);
    roles.open();
  };
  const profileModel = element("button", "", "quiet profile-model");
  profileModel.popoverTargetElement = settings;
  models.append(picker.trigger, profileModel);
  roleActions.append(roles.trigger, roles.clear, restore, reset);

  const editor = element("div", "", "editor");
  const status = element("div", "", "turn-status");
  const activity = element("div", "", "activity");
  const messages = element("div", "", "messages");
  const hint = element("p", "", "hint");
  const feedback = element("p", "", "feedback");
  const actions = element("div", "", "actions");
  const check = element("button");
  const preview = element("button", t("预览与编辑", "Preview and edit"), "quiet preview-handoff");
  const cancel = element("button", t("取消当前整轮", "Cancel entire turn"), "cancel");
  const send = element("button", "", "primary send");
  send.append(icon("M12 20V4m-7 7 7-7 7 7"));
  const steering = createSteering(session, input, update);
  hint.setAttribute("role", "status");
  hint.id = "turn-hint";
  feedback.setAttribute("role", "status");
  feedback.tabIndex = 0;
  const handoff = createHandoff(session, input, submit, currentHash);
  const recheck = element("button", t("核实投递", "Check delivery"), "quiet");
  recheck.hidden = true;
  let catalog = 0;
  let retry: { request: HandoffRequest; valid: () => boolean } | undefined;
  let delivery: {
    root: RootView; ack: Negotiated; instance: string; generation: number; hash: string | undefined; notice: string;
    state: "checking" | "unknown" | "unsent" | "recorded"; restore?: () => void;
  } | undefined;
  settings.append(handoff.details);
  const attachments = createMediaPicker(() => {
    const { generation, connection } = session;
    const owner = draft;
    const { revision } = owner;
    if (connection.status !== "connected" || !connection.negotiated.capabilities.includes("media_attachments")) return;
    return file => {
      if (draft !== owner || draft.revision !== revision || session.generation !== generation || session.connection !== connection
          || session.deleteBlocked || session.workflowTree) return;
      draft.attachment = { file, instance: connection.negotiated.instance_id };
      edited();
      input.focus();
    };
  }, () => {
    if (session.deleteBlocked) return;
    delete draft.attachment;
    edited();
  }, input, icon("M20.5 11.2 11 20.7a6 6 0 0 1-8.5-8.5l10-10a4 4 0 0 1 5.7 5.7l-9.4 9.4a2 2 0 0 1-2.8-2.8l8.7-8.7"));
  const archive = element("div", "", "project-records");
  archive.append(workflowRecords, mediaRecords);
  document.getElementById("browser")!.append(archive);
  activity.append(preview, recheck, check, cancel);
  messages.append(feedback, hint);
  status.append(messages, activity);
  actions.append(attachments.pick, handoff.materials, models, steering.toggle, send, picker.menu);
  editor.append(steering.strip, attachments.row, input, actions);
  const card = element("section", "", "chat-card cancel-run");
  card.hidden = true;
  card.setAttribute("aria-label", t("确认取消整轮", "Confirm cancellation"));
  const identity = element("p");
  const keep = element("button", t("继续运行", "Keep running"));
  const confirm = element("button", t("确认取消整轮", "Confirm cancellation"), "cancel");
  const buttons = element("div", "", "line");
  buttons.append(keep, confirm);
  card.append(element("h3", t("取消当前轮次及其所有活动子任务？", "Cancel this turn and all its active subtasks?")), identity, buttons);
  document.getElementById("conversation-cards")!.append(card);
  panel.append(status, editor, manual, settings);
  panel.hidden = true;
  document.getElementById("compose-stage")!.append(panel);

  // Keep aliases separate while editing, but retire every alias on removal.
  const drafts = new Map<string, Map<string, ComposerDraft>>();
  function draftsFor(tree: string) {
    let group = drafts.get(tree);
    if (!group) {
      group = new Map<string, ComposerDraft>();
      drafts.set(tree, group);
    }
    return group;
  }
  const names = Object.keys(controls) as (keyof typeof controls)[];
  let draft: ComposerDraft;
  let target: (RunParams & { generation: number; instance: string }) | undefined;
  let main: { current(): boolean; binding?: TurnModel; message: string } | undefined;

  // This is a display default, never a draft edit. In particular, it must
  // neither exclude a profile nor be carried over to a continuation.
  function refreshMain(force = false) {
    const { workspace, selectedTree, connection, generation } = session;
    if (!workspace || selectedTree || connection.status !== "connected" || !connection.negotiated.capabilities.includes("config_catalog")) {
      main = undefined;
      return;
    }
    if (!force && main?.current()) return;
    const current = (): boolean => main?.current === current && connection === session.connection
      && workspace === session.workspace && generation === session.generation && !session.selectedTree;
    main = { current, message: t("正在读取主模型…", "Loading the main model…") };
    void catalogModel("running", current).then(binding => {
      if (!current()) return;
      if (binding && draft.inherited && !sameModel(draft.inherited, binding) && !draft.edits.model && !draft.profile
          && hasInput(draft.edits.input?.value ?? "") && draft.unresolvedAt === undefined && (!draft.sending || draft.checkingModel)) {
        draft.error = t("主模型已变化，草稿已保留。请核对新主模型后再发送。",
          "The main model changed. Your draft is safe. Check the new model before sending.");
      }
      main = binding ? { current, binding, message: "" } : { current, message: t("未找到主模型，请在设置中配置或选择模型。",
        "No main model found. Set one in Settings or choose a model.") };
      update();
    }, () => {
      if (!current()) return;
      main = { current, message: t("主模型读取失败，请重新打开模型目录或手填后端和完整引用。",
        "Could not load the main model. Reopen the catalog or enter the driver and full model reference.") };
      update();
    });
  }
  let options: { current(): boolean; driver: string; model: string; levels?: string[] } | undefined;
  function rememberOptions(driver: string, model: string, levels?: string[]) {
    const { connection, generation } = session;
    const owner = draft;
    const current = (): boolean => options?.current === current && generation === session.generation
      && connection === session.connection && owner === draft;
    const request: NonNullable<typeof options> = { current, driver, model };
    if (levels) request.levels = levels;
    options = request;
    return request;
  }
  function updateEffort(driver: string | undefined, model: string, locked: boolean) {
    const selected = draft.effort;
    if (!selected) return false;
    const { connection, selectedTree, root } = session;
    const caps = connection.status === "connected" && connection.negotiated.capabilities;
    const allowed = caps && caps.includes("turn_effort") && caps.includes("turn_selection") && caps.includes("config_catalog")
      && !locked && (!selectedTree || root?.effort_locked === false) && driver && model.includes("/")
      && (!draft.edits.provider || model.split("/", 1)[0] === draft.edits.provider.value);
    let levels: string[] | undefined;
    if (!allowed) options = undefined;
    else if (options?.current() && options.model === model && options.driver === driver) {
      levels = options.levels;
    } else {
      const request = rememberOptions(driver, model);
      void catalogModel("running", request.current, model).catch(() => undefined).then(item => {
        if (!request.current()) return;
        request.levels = item?.driver === driver ? item.efforts ?? [] : [];
        update();
      });
    }
    return selected.driver !== driver || selected.model !== model || !levels?.includes(selected.value);
  }

  let roleMenu: { current(): boolean; choice: ReturnType<typeof createRoleChoice> } | undefined;
  function updateRole(locked: boolean) {
    const { workspace, generation, connection, selectedTree, root } = session;
    if (roleMenu && (locked || !roleMenu.current())) {
      roleMenu.choice.close();
      roleMenu = undefined;
    }
    if (locked || selectedTree || connection.status !== "connected" || !connection.negotiated.capabilities.includes("turn_selection")) {
      roleSlot.textContent = selectedTree ? root?.selection.role ?? t("待核实", "Unverified") : draft.edits.role?.value ?? "general";
      return;
    }
    if (!roleMenu) {
      const owner = draft;
      const current = () => draft === owner && connection === session.connection && generation === session.generation
        && workspace === session.workspace && !session.selectedTree && !session.workflowTree && !session.deleteBlocked
        && !draft.profile && connection.negotiated.capabilities.includes("turn_selection");
      const choice = createRoleChoice({
        ack: connection.negotiated, owner, current, value: () => owner.edits.role?.value ?? "general", label: labels.role,
        onPick(role) {
          if (!current() || role === "web") return;
          if (role === "general") delete owner.edits.role;
          else owner.edits.role = { value: role };
          edited();
        },
      });
      roleMenu = { current, choice };
      roleSlot.replaceChildren(choice.root);
    }
    roleMenu.choice.refresh();
  }

  function refreshModels() {
    ++catalog;
    if (delivery) delete delivery.restore;
    handoff.invalidate();
    retry = undefined;
    options = undefined;
    if (picker.menu.matches(":popover-open")) picker.menu.hidePopover();
    refreshMain(true);
    update();
  }

  function edited() {
    retry = undefined;
    roleMenu?.choice.close();
    // Clearing a previously empty field after editing is still a new draft.
    draft.revision = (draft.revision ?? 0) + 1;
    if (draft.unresolvedAt === undefined) delete draft.error;
    update();
  }

  function nextRequest() {
    if (session.deleteBlocked) return t("正在确认删除结果，草稿和下一轮选择暂时只读。",
      "Checking the deletion result. Your draft and next-turn settings are read-only.");
    if (draft.readOnlyReason) return draft.readOnlyReason;
    if (session.root?.handoff_state === "unconfirmed" && delivery?.state !== "unsent") return delivery?.state === "checking"
      ? t("正在核实原交接回执…", "Checking the original handoff receipt…") : modelHint("handoff_delivery_unconfirmed");
    if (draft.preparingHandoff) return t("正在准备交接文字…", "Preparing conversation text for handoff…");
    if (draft.checkingModel) return t("正在核对模型…", "Checking model…");
    if (pickedTarget(draft) && session.connection.status === "connected"
        && !session.connection.negotiated.capabilities.includes("config_catalog")) {
      return t("缺少模型目录权限，无法复核已选模型。请重连或撤销换模。",
        "Cannot verify the selected model without catalog access. Reconnect or undo the model change.");
    }
    const next = nextTurn(session, draft, session.root?.effort_locked ?? profiledTrees.has(session.selectedTree), main?.binding);
    if (typeof next !== "string" && retry?.valid()) return retry.request;
    if (typeof next !== "string" && !draft.profile && !draft.edits.model && main?.message) return main.message;
    if (typeof next === "string" || !draft.attachment || session.connection.status !== "connected") return next;
    return mediaProblem(draft.attachment, session.connection.negotiated) || next;
  }

  function hasInput(text: string) {
    return !!draft.attachment || /\P{White_Space}/u.test(text);
  }

  // A downgraded connection cannot distinguish a cold frozen profile or
  // preview archived user messages. Keep the explicit flow in either case.
  function automaticHandoff() {
    return session.root?.effort_locked === false && session.connection.status === "connected" && supportsShared(session.connection.negotiated);
  }

  // A later explicit selection, even of the same revision, owns a new check.
  function watchProfile(workspace: string) {
    const choice = draft?.profile;
    if (!choice || choice.workspace !== workspace || !currentProfile(session, choice)) return;
    return {
      ref: choice.ref,
      invalidate() {
        if (draft.profile !== choice || !currentProfile(session, choice)) return;
        choice.invalid = true;
        update();
      },
    };
  }

  function canCancel() {
    const { root } = session;
    return !session.deleteBlocked && session.caughtUp && root?.state === "running" && root.tree_id === session.selectedTree
      && !(draft.cancel?.run === root.run_id && draft.cancel.blocked);
  }

  function confirmedTarget() {
    const { connection, generation, root } = session;
    return target && !card.hidden && connection.status === "connected"
      && target.instance === connection.negotiated.instance_id && target.generation === generation
      && target.tree_id === root?.tree_id && target.run_id === root.run_id && canCancel();
  }

  function mustReopen() {
    return !!session.selectedTree && (!session.caughtUp ||
      (draft.unresolvedAt !== undefined ? draft.unresolvedAt === session.generation : !!draft.cancel));
  }

  function update(event?: TreeEvent) {
    const { workspace, selectedTree, root, connection, workflowTree } = session;
    handoff.update(event?.type === "handoff.compacted");
    picker.update();
    refreshMain();
    panel.hidden = !workspace || connection.status === "closed";
    if (panel.hidden) {
      if (draft) steering.render(draft, event);
      if (draft) roles.update();
      showSettings(false);
      card.hidden = true;
      return;
    }
    const group = draftsFor(selectedTree);
    const current = group.get(workspace) ?? { edits: {} };
    if (draft !== current) {
      draft = current;
      group.set(workspace, draft);
      last.open = false;
      showSettings(false);
    }
    if (!card.hidden && !confirmedTarget()) closeCancel();
    checkDelivery(event);
    if (retry && !retry.valid()) retry = undefined;
    steering.render(draft, event);
    const guiding = steering.editing;
    for (const name of names) {
      const value = guiding && name === "input" ? steering.value : draft.edits[name]?.value ?? "";
      if (controls[name].value !== value) controls[name].value = value;
    }
    const selected = choices.filter((name) => draft.edits[name]);
    const profiled = root?.effort_locked ?? profiledTrees.has(selectedTree);
    const stagedRole = !!draft.profile;
    roles.update();
    if (workflowTree || guiding) showSettings(false);
    // A cold tree can be identified after a user has already typed a draft.
    // Keep that text copyable without offering a normal turn.
    editor.hidden = workflowTree && !draft.edits.input && !draft.attachment;
    actions.hidden = workflowTree;
    manual.hidden = workflowTree || guiding;
    models.hidden = attachments.pick.hidden = guiding;
    editor.classList.toggle("guiding", guiding);
    picker.trigger.hidden = fields.hidden = reset.hidden = stagedRole;
    profileModel.hidden = !stagedRole;
    if (!selected.length || !settings.matches(":popover-open")) heading.textContent = stagedRole ? t("恒星绑定", "Star binding") : t("模式与绑定", "Mode and binding");
    const capable = connection.status !== "connected" || connection.negotiated.capabilities.includes("turn_selection");
    antigravity.disabled = connection.status !== "connected" || !!antigravityProblem(connection.negotiated);
    // Keep the confirmed draft copyable, but do not accept edits a late
    // delete receipt would discard. The lock follows this tree across views.
    const deleting = session.deleteBlocked;
    if (deleting && draft.sending) draft.revision = (draft.revision ?? 0) + 1;
    const video = draft.attachment && videoMime(draft.attachment.file.type);
    const canVideo = connection.status === "connected" && supportsVideoInput(connection.negotiated);
    attachments.render(guiding ? undefined : draft.attachment, connection.status === "connected" && connection.negotiated.capabilities.includes("media_attachments"),
      deleting || workflowTree || guiding, canVideo ? "both" : "image");
    input.readOnly = deleting || workflowTree;
    manual.disabled = deleting || workflowTree;
    picker.trigger.disabled = manual.disabled || stagedRole;
    if ((deleting || workflowTree || guiding) && picker.menu.matches(":popover-open")) picker.menu.hidePopover();
    for (const name of ["driver", "model", "provider", "mode"] as const) {
      controls[name].disabled = deleting || stagedRole || workflowTree || !capable || profiled && name === "mode";
    }
    updateRole(deleting || stagedRole || workflowTree || guiding || profiled || !!draft.sending);
    reset.disabled = deleting || stagedRole || workflowTree || (!selected.length && !draft.effort);
    const staged = controls.model.value || controls.driver.value || controls.provider.value;
    restore.hidden = !staged || stagedRole || workflowTree;
    restore.disabled = deleting;
    const binding = main?.binding;
    if (binding && !selectedTree) draft.inherited = binding;
    const source = root?.selection;
    const driver = controls.driver.value || source?.driver || (controls.model.value ? "native" : binding?.driver);
    const reference = controls.model.value || (selectedTree ? source?.model : binding?.model);
    const staleEffort = updateEffort(driver, reference ?? "", stagedRole || profiled || workflowTree);
    const model = reference ?? (selectedTree ? t("等待同步", "Waiting for sync")
      : main?.message ? t("待核对", "Needs review") : t("Core 默认", "Core default"));
    const mode = selectedTree ? t(`当前 · ${source?.requested_mode ?? "待核实"}`, `Current · ${source?.requested_mode ?? "Unverified"}`) : t("默认 · agent", "Default · agent");
    if (controls.mode.options[0].text !== mode) controls.mode.options[0].text = mode;
    const selection = selected.map(name => `${labels[name]} ${draft.edits[name]!.value}`).join(" · ");
    const { trigger, label } = picker;
    const origin = !controls.model.value && binding ? sources[binding.basis] : "";
    const prefix = selectedTree ? t("下一轮", "Next turn") : staged ? t("本次", "This turn") : t("主模型", "Main model");
    const display = draft.profile?.automatic ? t("自动选择", "Automatic") : draft.profile?.model || model;
    const name = display.slice(display.indexOf("/") + 1) || display;
    const effortLabel = draft.effort ? draft.effort.value + (staleEffort ? t(" · 待核实", " · Unverified") : "")
      : profiled && root?.effort && source?.driver === driver && source?.model === reference ? root.effort : t("继承", "Inherit");
    show(label, name);
    show(picker.level, effortLabel);
    const agent = !staged && source ? session.currentAgent
      : driver && (controls.driver.value || source || !selectedTree && !controls.model.value) ? driverAgent(driver) : undefined;
    markModel(trigger, agent);
    profileModel.disabled = deleting || workflowTree;
    if (draft.profile) {
      show(profileModel, `${draft.profile.ref.profile_id} · ${name}`);
      profileModel.title = draft.profile.label;
      const fixed = draft.profile.automatic ? undefined : driverAgent(draft.profile.driver);
      markModel(profileModel, fixed);
      profileModel.setAttribute("aria-label", [fixed && agentNames[fixed], profileModel.textContent].filter(Boolean).join(" · "));
    }
    const role = draft.edits.role?.value || source?.role || (!selectedTree && "general");
    show(active, source ? t(`当前 · ${source.driver} · ${source.model}${root?.effort ? " · 强度 " + root.effort : ""} · 职责 ${source.role} · 生效模式 ${source.effective_mode}`,
      `Current · ${source.driver} · ${source.model}${root?.effort ? " · Effort " + root.effort : ""} · Role ${source.role} · Effective mode ${source.effective_mode}`) : "");
    show(planned, draft.profile?.automatic ? [draft.profile.label, automaticStarHint, draft.profile.ref.revision].join("\n") : draft.profile ? t(`恒星预检 · ${draft.profile.driver} · ${draft.profile.label}\n版本 ${draft.profile.ref.revision}`,
      `Star preflight · ${draft.profile.driver} · ${draft.profile.label}\nRevision ${draft.profile.ref.revision}`)
      : [prefix, agent ? agentNames[agent] : driver, model, origin, draft.effort && t("强度 ", "Effort ") + draft.effort.value, role && t("职责 ", "Role ") + role, controls.mode.value || mode].filter(Boolean).join(" · "));
    trigger.title = [active.textContent, planned.textContent, effortLabel, selection, !staged && main?.message].filter(Boolean).join("\n");
    trigger.setAttribute("aria-label", t(`选择下一轮模型，${trigger.title}`, `Choose the next model, ${trigger.title}`));
    trigger.classList.toggle("staged", !!staged || !!draft.effort);
    const effective = draft.profile?.effectiveMode ?? (role === "explore" ? "plan" :
      controls.mode.value || source?.effective_mode || (selectedTree ? "" : "agent"));
    const changed = !!source && effective !== source.effective_mode;
    const bits = draft.profile?.permission ?? (!changed && !staged ? source?.effective_permission : undefined);
    const access = !effective ? t("权限待核实", "Access unverified") : effective === "plan" ? t("只读", "Read-only") : bits === undefined ? t("代理模式", "Agent mode")
      : (bits & 1) ? t("可写入", "Can write") : t("受限代理", "Limited agent");
    show(permission, (changed ? t("下轮 · ", "Next · ") : "") + access);
    manual.title = [active.textContent, planned.textContent, bits !== undefined ? t("权限位 ", "Permission bits ") + bits : "", t("模式、恒星、手填模型与回执", "Mode, star, manual model and receipts")].filter(Boolean).join("\n");
    manual.setAttribute("aria-label", t(`${permission.textContent}，${manual.title}`, `${permission.textContent}, ${manual.title}`));
    manual.classList.toggle("staged", changed || !!draft.edits.role);
    const inherited = profiled ? t("此会话沿用已绑定恒星和请求模式，普通续轮不能换模型。切换后端需先交接。",
      "This conversation keeps its star and requested mode. You cannot switch models on a normal turn. Prepare a handoff to switch drivers.")
      : selectedTree ? t("留空沿用当前绑定，续轮不能更换根任务职责。",
        "Leave blank to keep the current binding. The root role cannot change on subsequent turns.") : t("留空继承主模型及其后端，默认职责为 general。",
        "Leave blank to use the main model and its driver. The default role is general.");
    show(note, stagedRole ? t("恒星模板设定模式和职责。清除恒星后可手动选择。",
      "The star profile sets the mode and role. Clear the star to choose them manually.") : capable ? t(`${inherited}手填模型时请核对后端和实例。explore 始终只读。`,
      `${inherited} Check the driver and instance for a manually entered model. The explore role is always read-only.`)
      : t("本次连接不支持轮次选择，可清除已暂存的选择。", "This connection cannot change turn settings. You can clear your pending selection."));

    const result = draft.sent;
    last.hidden = !result || !!(root && result.run_id !== root.run_id && result.previous !== root.run_id);
    if (!last.hidden && result) {
      show(sentIds, t(`树 ID ${result.tree_id}\n轮次 ID ${result.run_id}`, `Tree ID ${result.tree_id}\nRun ID ${result.run_id}`));
      // The local receipt cannot override an archived or withheld message.
      if (result.input && hasInputHistory(connection)) result.input = "";
      show(sent, result.input);
    } else show(sent, "");
    const next = nextRequest();
    const transfer = typeof next !== "string" && "prepare" in next ? next : undefined;
    const direct = transfer && !transfer.expected && !retry && automaticHandoff() ? transfer : undefined;
    const review = transfer && !direct;
    const waiting = draft.unresolvedAt !== undefined;
    if (root && draft.cancel && (root.run_id !== draft.cancel.run || root.state !== "running")) {
      delete draft.cancel;
    }
    const cancellation = draft.cancel;
    const cancelMessage = cancellation?.message && !root ? t(`轮次 ${cancellation.run} · ${cancellation.message}`,
      `Turn ${cancellation.run} · ${cancellation.message}`) : cancellation?.message;
    const drafting = root?.state === "running" && !waiting && !workflowTree && !deleting && session.caughtUp && !draft.sending;
    const sendHint = staleEffort && typeof next !== "string" ? t("请重选强度或恢复默认。", "Reselect the effort or restore the default.")
      : typeof next === "string" ? (next === draft.error || drafting ? "" : next)
      : direct ? t(`向 ${direct.prepare.driver} · ${direct.prepare.model} 共享筛选后的资料，不含附件。无法核实旧线程时先暂停。`,
        `Share selected context with ${direct.prepare.driver} · ${direct.prepare.model}, without attachments. Pauses if the old thread cannot be verified.`)
      : review ? t("先核对交接正文，确认后才会发送下一轮。", "Review the handoff text first. The next turn starts only after you confirm.")
      : !draft.profile?.automatic && (draft.profile?.driver ?? driver) === "antigravity" ? t("Antigravity CLI 仅支持无额外系统规则的文本对话。需现场批准的操作默认拒绝，已有官方策略仍生效。",
        "Antigravity CLI supports text conversations without extra system rules. Actions requiring live approval are denied by default. Existing official policies still apply.")
      : video ? t("可只发视频或附问题。需 Native Gemini 开启 videoInput，恒星须允许视频。最多 8 MiB、60 秒，追问时会回放原视频。",
        "Send a video alone or with a question. Requires Native Gemini with videoInput and a star that allows video if selected. Up to 8 MiB and 60 seconds. Follow-ups replay the video.")
      : draft.attachment ? t("可只发图片。发送时上传原图，需 Native Chat 或 Responses 模型开启 imageInput，恒星也须允许图片。",
        "You can send an image alone. The original uploads when you send. Requires a Native Chat or Responses model with imageInput. A selected star must also allow images.") : "";
    const routing = draft.profile?.automatic && !draft.sending && !waiting && !workflowTree;
    show(hint, guiding ? "" : routing ? [sendHint, automaticStarHint].filter(Boolean).join(" ") : sendHint);
    const status = root?.handoff_state === "unconfirmed" || root?.handoff_state === "pending" ? handoff.details.textContent : "";
    show(feedback, [draft.error, draft.cancelNotice, cancelMessage, delivery?.notice || status].filter(Boolean).join("\n"));
    check.hidden = !waiting && !draft.cancelNotice;
    check.disabled = connection.status !== "connected" || session.loading;
    if (!check.hidden) check.textContent = mustReopen() ? t("重新核实会话", "Recheck conversation")
      : waiting ? t("已核实，恢复发送", "Verified, resume sending") : t("已核实，关闭提示", "Verified, dismiss");
    cancel.hidden = root?.state !== "running" || !card.hidden;
    cancel.disabled = !canCancel();
    input.setAttribute("aria-label", guiding ? t("文字引导", "Text guidance") : workflowTree ? t("未发送的普通草稿，只读", "Unsent regular draft, read-only") : selectedTree ? t("下一轮草稿", "Next turn draft") : t("新对话草稿", "New conversation draft"));
    input.placeholder = guiding ? t("补充方向或要求", "Add instructions")
      : root?.state === "running" ? t("起草下一轮任务，当前轮结束后手动发送",
      "Draft your next message. Send it after this turn ends.")
      : review ? t("输入任务，Ctrl+Enter 准备交接", "Enter a task, Ctrl+Enter to prepare handoff") : draft.attachment ? t("添加说明（可选），Ctrl+Enter 发送附件",
        "Add a message (optional), Ctrl+Enter to send the attachment") : t("描述任务，Ctrl+Enter 发送", "Describe a task, Ctrl+Enter to send");
    const action = guiding ? steering.queue ? t("排队引导", "Queue guidance") : t("发送引导", "Send guidance")
      : review ? t("准备交接", "Prepare handoff") : direct ? t("交接文字并发送", "Hand off text and send")
      : selectedTree ? t("发送下一轮", "Send next turn") : t("新建并发送", "Create and send");
    send.title = `${action} (Ctrl+Enter)`;
    send.setAttribute("aria-label", send.title);
    if (guiding && steering.warned) send.setAttribute("aria-describedby", "steer-hint");
    else if (direct || draft.profile?.automatic) send.setAttribute("aria-describedby", hint.id);
    else send.removeAttribute("aria-describedby");
    send.disabled = guiding ? steering.disabled : !!staleEffort || typeof next === "string" || !hasInput(next.input);
    preview.hidden = guiding || !direct;
    preview.disabled = send.disabled;
  }

  for (const name of names) {
    const control = controls[name];
    control.oninput = () => {
      if (control.disabled || session.workflowTree || session.deleteBlocked) return;
      if (name === "input" && steering.editing) return steering.edit(control.value);
      if (name === "driver" || name === "model" || name === "provider") {
        delete draft.effort;
        delete draft.picked;
      }
      if (control.value) draft.edits[name] = { value: control.value };
      else delete draft.edits[name];
      edited();
    };
  }
  reset.onclick = () => {
    if (reset.disabled) return;
    delete draft.effort;
    delete draft.picked;
    for (const name of choices) delete draft.edits[name];
    edited();
    settings.focus();
  };
  restore.onclick = () => {
    if (restore.hidden || restore.disabled || session.deleteBlocked || session.workflowTree || draft.profile) return;
    delete draft.effort;
    delete draft.picked;
    delete draft.edits.driver;
    delete draft.edits.model;
    delete draft.edits.provider;
    refreshMain(true);
    edited();
    showSettings(false);
    picker.trigger.focus();
  };
  check.onclick = () => {
    if (check.disabled || check.hidden) return;
    if (mustReopen()) {
      void session.openTree(session.selectedTree);
    } else if (draft.unresolvedAt !== undefined) {
      delete draft.unresolvedAt;
      delete draft.error;
      update();
    } else {
      delete draft.cancelNotice;
      update();
    }
    input.focus();
  };

  // A continuation uses Core's original binding. Check the catalog only
  // for an explicit effort or a newly selected target.
  function pickedTarget(owner: ComposerDraft) {
    if (!owner.picked || owner.picked.edit !== owner.edits.model) return false;
    const source = session.root?.selection;
    return !source || source.model !== owner.picked.edit.value || source.driver !== owner.edits.driver?.value;
  }

  async function verifyModel(owner: ComposerDraft, current: () => boolean, inherited?: TurnModel) {
    const { profile, edits } = owner;
    if (profile) {
      try {
        const { result, canSelect, profile: declaration } = await createProfileReader(session, current).preflight(profile.ref);
        if (!current()) return false;
        if (result.state === "allowed" && canSelect() && profile.effectiveMode === result.selection.effective_mode
          && (profile.automatic ? declaration.binding.slot === "default"
            : sameModel(profile, result.selection) && profile.permission === result.selection.effective_permission)) return true;
        profile.invalid = true;
        owner.error = t("恒星的模型或准入条件已变化，草稿已保留。请重新预检并选用恒星。",
          "The star's model or eligibility changed. Your draft is safe. Run preflight and select the star again.")
          + (result.state === "blocked" ? " " + (modelHint(result.reason) || result.reason) : "");
      } catch (error) {
        if (!current()) return false;
        if (profileRejected((error as BridgeError)?.code)) profile.invalid = true;
        owner.error = t("无法复核恒星，草稿已保留。", "Could not verify the star. Your draft is safe.") + profileProblem(error);
      }
      return false;
    }
    const ref = edits.model?.value ?? (session.selectedTree ? owner.effort?.model : undefined);
    try {
      const checked = await catalogModel("running", current, ref);
      if (!current()) return false;
      if (owner.effort && (!checked || !sameModel(owner.effort, checked) || !checked.efforts?.includes(owner.effort.value))) {
        owner.error = t("强度选项已变化，草稿已保留。请重新选择。", "Effort options changed. Your draft is safe. Choose an effort again.");
        refreshModels();
        return false;
      }
      if (pickedTarget(owner) || owner.effort) {
        const { connection, root } = session;
        if (!checked?.item || owner.picked?.configured && !checked.item.configured
          || checked.driver !== (edits.driver?.value ?? owner.effort?.driver)
          || connection.status !== "connected" || admission(checked.item, root?.selection, edits, connection.negotiated,
            root?.effort_locked ?? profiledTrees.has(session.selectedTree)).state === "blocked") {
          owner.error = t("模型目标或准入条件已变化，草稿已保留。请重新选择。",
            "Model or eligibility changed. Your draft is safe. Choose again.");
          return false;
        }
      }
      if (session.selectedTree) return true;
      if (!ref) {
        if (checked && inherited && sameModel(checked, inherited)) return true;
        owner.error = t("主模型已变化，草稿已保留。请核对新主模型后再发送。",
          "The main model changed. Your draft is safe. Check the new model before sending.");
        refreshMain(true);
      } else {
        if (checked && checked.driver === (edits.driver?.value ?? "native")) return true;
        owner.error = checked ? t("模型与后端不符，请重新选择。", "Model and driver do not match. Choose again.") : t("新会话目录中没有此模型键。请先在设置中保存或重新选择。",
          "This model key is missing from the new conversation catalog. Save it in Settings or choose another model.");
      }
    } catch (error) {
      if (!current()) return false;
      // A manual selection is self-contained even without a readable catalog.
      if (ref && !owner.effort && !pickedTarget(owner) && (error as BridgeError)?.code !== "config_conflict") return true;
      owner.error = t("无法核对新会话目录，草稿已保留。请刷新后重新发送。",
        "Could not check the new conversation catalog. Your draft is safe. Refresh and send again.");
      if (!ref) refreshMain(true);
    }
    return false;
  }

  function pauseForReview(request: HandoffRequest, initial?: PreparedTransfer) {
    const { root, connection, generation } = session;
    const owner = draft;
    const { revision } = draft;
    retry = { request, valid: () => session.root === root && session.generation === generation
      && session.connection === connection && session.caughtUp && draft === owner && draft.revision === revision
      && draft.edits.input?.value === request.input && !session.deleteBlocked && !session.workflowTree };
    if (!retry.valid()) return;
    handoff.preview(request, draft, initial);
    update();
  }

  function emptyForRestore(owner: ComposerDraft) {
    return !owner.sending && !owner.attachment && !Object.keys(owner.edits).length
      && !owner.effort && !owner.profile && owner.unresolvedAt === undefined;
  }

  function currentHash() {
    const { root, generation, connection } = session;
    if (!root || connection.status !== "connected") return;
    const attempt = draft.attempt;
    if (attempt?.ack === connection.negotiated && attempt.instance === connection.negotiated.instance_id
      && attempt.generation === generation && attempt.run === root.run_id) return attempt.hash;
    if (delivery?.ack === connection.negotiated && delivery.instance === connection.negotiated.instance_id && delivery.generation === generation
      && delivery.root.tree_id === root.tree_id && delivery.root.run_id === root.run_id) return delivery.hash;
    return root.handoffConfirmation;
  }

  // A compacted event proves a product exists. Neither that event nor
  // a terminal turn establishes delivery. Read the authoritative receipt once
  // per transition, even when the user never opens the handoff details.
  function checkDelivery(event?: TreeEvent, refresh = false) {
    const { root, connection, generation, workspace } = session;
    const attempt = draft.attempt;
    recheck.hidden = true;
    if (attempt && (connection.status !== "connected" || connection.negotiated !== attempt.ack || connection.negotiated.instance_id !== attempt.instance
      || attempt.generation !== generation || attempt.catalog !== catalog || event?.type === "context.changed"
      || root && root.run_id !== attempt.run && root.run_id !== draft.sent?.previous)) delete draft.attempt;
    if (!root?.handoff_state || root.effort_locked && root.handoff_state !== "unconfirmed"
      || connection.status !== "connected" || root.tree_id !== session.selectedTree
      || !supportsShared(connection.negotiated) || session.workflowTree || session.deleteBlocked || !session.caughtUp) {
      delivery = undefined;
      return;
    }
    const ack = connection.negotiated;
    const instance = ack.instance_id;
    const hash = currentHash();
    const unconfirmed = root.handoff_state === "unconfirmed";
    const saved = draft.attempt?.run === root.run_id ? draft.attempt : undefined;
    if (!unconfirmed && saved && saved.action !== "replace") {
      if (root.handoff_state === "applied") delete draft.attempt;
      delivery = { root, ack, instance, generation, hash, notice: "", state: "recorded" };
      return;
    }
    if (!refresh && delivery?.ack === ack && delivery.instance === instance && delivery.generation === generation && delivery.hash === hash
      && delivery.root.tree_id === root.tree_id && delivery.root.run_id === root.run_id
      && delivery.root.handoff_state === root.handoff_state && event?.type !== "handoff.compacted"
      && (unconfirmed ? delivery.root === root : delivery.state === "recorded" || delivery.root.state === root.state)) {
      recheck.hidden = delivery.state !== "unknown" && !delivery.restore;
      recheck.disabled = !!delivery.restore && !emptyForRestore(draft);
      recheck.textContent = delivery.restore ? t("恢复原问题和选排", "Restore question and choices") : t("核实投递", "Check delivery");
      return;
    }
    if (draft.sending) {
      delivery = undefined;
      return;
    }
    const owner = draft;
    const state = delivery = { root, ack, instance, generation, hash, notice: "", state: "checking" } as NonNullable<typeof delivery>;
    const current = () => delivery === state && draft === owner && connection === session.connection && ack.instance_id === instance
      && generation === session.generation && workspace === session.workspace && !session.deleteBlocked && session.caughtUp && supportsShared(ack)
      && session.selectedTree === root.tree_id && session.root?.run_id === root.run_id && session.root.start_seq === root.start_seq
      && session.root.handoff_state === root.handoff_state && (!unconfirmed || session.root === root);
    const params = { tree_id: root.tree_id, run_id: root.run_id };
    void get_turn_handoff({ params, ack, current }).then(receipt => {
      if (!current()) return;
      if (!receipt || !observeReceipt(session.root!, receipt, hash, saved)) throw { code: "invalid_result" };
      state.hash = receipt.confirmation_sha256;
      state.notice = importStatus(receipt);
      if (!unconfirmed) {
        state.state = "recorded";
        if (receipt.state === "applied" && owner.attempt === saved) delete owner.attempt;
        return;
      }
      const reason = confirmedFailure(root, receipt, saved);
      if (!reason) {
        state.state = "recorded";
        state.notice = [state.notice, modelHint("handoff_delivery_unconfirmed")].filter(Boolean).join(" ");
        return;
      }
      state.state = "unsent";
      const hint = reason === "import_incomplete" ? t("导入未完成。", "Import incomplete.") : modelHint(reason);
      state.notice = [state.notice, hint, t("目标未收到本轮内容。", "The target did not receive this turn.")].filter(Boolean).join(" ");
      if (!saved || owner.attempt !== saved || catalog !== saved.catalog) return;
      delete owner.attempt;
      state.restore = () => {
        if (!current() || catalog !== saved.catalog || !emptyForRestore(owner)) return;
        delete state.restore;
        owner.edits = saved.edits;
        if (saved.effort) owner.effort = saved.effort;
        if (saved.picked) owner.picked = saved.picked;
        owner.error = t("已恢复问题和目标，请重新预览确认。", "Restored the question and target. Review and confirm again.");
        const request = saved.request;
        if (reason === "handoff_resume_unverified" && request.context) {
          pauseForReview({ ...request, context: { ...request.context, fresh: true }, expected: reason });
        } else pauseForReview(request);
      };
      if (owner.revision === saved.revision && emptyForRestore(owner)) state.restore();
      else owner.error = t("未投递，已保留较新的草稿。清空草稿和选择后可恢复原问题。",
        "Not delivered. Your newer draft was kept. Clear the draft and selections to restore the original question.");
    }).catch(() => {
      if (!current()) return;
      state.state = "unknown";
      state.notice = t("无法核实压缩结果，请重新核实交接记录。", "Could not verify compaction. Recheck the handoff record.")
        + (unconfirmed ? " " + modelHint("handoff_delivery_unconfirmed") : "");
    }).finally(() => { if (current()) update(); });
  }
  recheck.onclick = () => {
    if (delivery?.restore) return delivery.restore();
    if (delivery?.state !== "unknown") return;
    checkDelivery(undefined, true);
    update();
  };

  async function submit(params: StartTurnParams, transfer?: HandoffRequest) {
    const { generation, connection, root, selectedTree } = session;
    if (session.workflowTree || session.deleteBlocked || draft.sending || draft.unresolvedAt !== undefined || connection.status !== "connected"
      || root?.handoff_state === "unconfirmed" && delivery?.state !== "unsent") return;
    const owner = draft;
    const { profile, attachment, revision, effort: submittedEffort } = owner;
    const version = catalog;
    const picked = owner.picked;
    let paused: HandoffRequest | undefined;
    let initial: PreparedTransfer | undefined;
    if (params.effort !== submittedEffort?.value) return;
    const submitted = { ...owner.edits };
    const inherited = !profile && !submitted.model && !selectedTree ? main?.binding : undefined;
    if (profile?.ref !== params.profile_ref || (attachment && (params.handoff || transfer))) return;
    const ack = connection.negotiated;
    const instance = ack.instance_id;
    if ((submittedEffort || pickedTarget(owner)) && !ack.capabilities.includes("config_catalog")) return;
    let ticketed = false;
    const current = () => version === catalog && session.connection === connection && connection.negotiated === ack && ack.instance_id === instance
      && generation === session.generation && params.workspace === session.workspace
      && session.selectedTree === selectedTree && session.root === root && !session.workflowTree
      && !session.deleteBlocked && !session.loading && (!selectedTree || (session.caughtUp
        && root?.tree_id === selectedTree && root.state !== "running" && !session.isRemoved(selectedTree)))
      && draft === owner && owner.revision === revision && owner.attachment === attachment && owner.effort === submittedEffort
      && owner.profile === profile && (!profile || currentProfile(session, profile))
      && (!inherited || main?.binding === inherited)
      && owner.edits.role === submitted.role && names.every(key => owner.edits[key] === submitted[key]);
    if (document.activeElement === send) input.focus();
    owner.sending = true;
    owner.preparingHandoff = !!transfer && !params.handoff;
    delete owner.error;
    update();
    try {
      if (transfer && !params.handoff) {
        if (!root || !current() || !automaticHandoff()) return;
        try {
          const prepared = await prepareTransfer(transfer, root, { ack, current });
          if (!current() || !automaticHandoff()) return;
          if (prepared.record.plan?.action === "replace" || !prepared.record.plan) {
            initial = prepared;
            paused = transfer;
            return;
          }
          params.handoff = confirmation(prepared);
          transfer = nextPreparation(transfer, prepared);
          owner.preparingHandoff = false;
          update();
        } catch (error) {
          if (!current()) return;
          const { message } = writeError(error);
          if ((error as BridgeError)?.code === "session_binding_missing") owner.readOnlyReason = message;
          else owner.error = t("交接准备失败，本轮未发送。", "Could not prepare the handoff. Nothing was sent. ") + message;
          return;
        }
      }
      ticketed = !!attachment || requiresTurnTicket(ack, params);
      if (attachment) {
        const scope = selectedTree ? { workspace: params.workspace, tree_id: selectedTree } : { workspace: params.workspace };
        try {
          const media_id = await stageMedia(attachment, scope, { ack, current }, update);
          params.attachments = [{ media_id }];
        } catch (error) {
          const failure = error as BridgeError;
          const hint = mediaFailure(attachment, failure);
          if (owner.attachment === attachment || attachment.invalid && uncertainWrites.has(failure.code)) {
            owner.error = attachment.invalid || [t("附件未就绪，本轮未投递。", "The attachment is not ready. Nothing was sent."), hint, failure.code, failure.request_id].filter(Boolean).join(" · ");
          }
          return;
        }
      }
      // Check after any upload, immediately before submitting the reviewed draft.
      if (submittedEffort || pickedTarget(owner) || !selectedTree && (profile || ack.capabilities.includes("config_catalog"))) {
        if (!current()) return;
        owner.checkingModel = true;
        update();
        if (!await verifyModel(owner, current, inherited) || !current()) return;
        owner.checkingModel = false;
        update();
      }
      const result = await start_turn({ params, ack, current });
      if (params.handoff?.action && transfer?.context && generation === session.generation && version === catalog
        && connection === session.connection && ack.instance_id === instance && owner === draft && !session.isRemoved(result.tree_id)) {
        owner.attempt = { request: transfer, run: result.run_id, hash: params.handoff.confirmation_sha256, action: params.handoff.action,
          ack, instance, generation, catalog: version, revision, edits: submitted, picked, effort: submittedEffort };
      }
      if (owner === draft) retry = undefined;
      delete owner.roleRegistration;
      // Each edit has its own identity, including edits back to the same value.
      for (const name of Object.keys(submitted) as Field[]) {
        if (owner.edits[name] === submitted[name]) delete owner.edits[name];
      }
      if (owner.effort === submittedEffort) delete owner.effort;
      if (owner.picked?.edit === submitted.model) delete owner.picked;
      if (profile && owner.profile === profile) delete owner.profile;
      if (attachment && owner.attachment === attachment) delete owner.attachment;
      if (session.isRemoved(result.tree_id)) return;
      const archived = hasInputHistory(connection) || hasInputHistory(session.connection);
      const sent = { ...result, input: archived ? "" : params.input, previous: root?.run_id ?? "" };
      // Continuations already have a stream. Never replace a run that beat its receipt.
      if (params.session_id) {
        owner.sent = sent;
        return;
      }
      const sameInstance = session.connection.status === "connected"
        && connection.negotiated.instance_id === session.connection.negotiated.instance_id;
      if (profile) profiledTrees.add(result.tree_id);
      const group = draftsFor(result.tree_id);
      if (sameInstance && generation === session.generation && draft === owner
        && (!ticketed || connection === session.connection)) {
        draftsFor("").delete(params.workspace);
        owner.sent = sent;
        group.set(params.workspace, owner);
        void session.openTree(result.tree_id);
      } else {
        // Without a session list the original new-chat draft is the only way
        // to find this tree. Keep just its IDs here, never a second input copy.
        owner.sent = { ...result, input: "", previous: "" };
        const created: ComposerDraft = group.get(params.workspace) ?? { edits: {} };
        created.sent ??= sent;
        group.set(params.workspace, created);
      }
      if (sameInstance) {
        if (params.workspace === session.workspace) session.refreshRoots();
        else void session.loadProjects();
      }
    } catch (error) {
      const refusal = (error as BridgeError | null)?.code;
      if (root && refusal && ticketed && (error as BridgeError).request_id && current() && supportsShared(ack)) {
        paused = afterRefusal(refusal, root, params, transfer);
        if (paused) {
          if (refusal === "handoff_context_overflow") owner.error = modelHint(refusal);
          return;
        }
      }
      if ((error as BridgeError)?.code === "session_binding_missing" && selectedTree) {
        owner.readOnlyReason = writeError(error).message;
        return;
      }
      if (!profile?.automatic && (profile?.driver ?? params.driver ?? root?.selection.driver) === "antigravity"
          && (error as BridgeError | null)?.code === "rules_error") {
        owner.error = t("Antigravity CLI 无法接收额外系统规则。请核对全局和项目的 AGENTS.md 及恒星提示词。若需保留这些规则，请选择支持它们的模型。\n",
          "Antigravity CLI cannot receive additional system rules. Check global and project AGENTS.md files and the star prompt. To keep those rules, choose a model that supports them.\n")
          + writeError(error).message;
        return;
      }
      if (ticketed) {
        const failure = error as BridgeError;
        const { code, request_id } = failure;
        const action = attachment ? t("附件发送", "Attachment submission")
          : profile ? t("恒星首发", "First turn with a star")
          : params.handoff ? t("交接发送", "Handoff submission") : selectedTree ? t("续轮", "Next turn") : t("发送", "Send");
        const info = [code, request_id].filter(Boolean).join(" · ");
        if (code === "handoff_delivery_unconfirmed") {
          owner.unresolvedAt = generation;
          owner.error = modelHint(code) + "\n" + info;
        } else if (uncertainWrites.has(code) || code === "protocol_error") {
          owner.unresolvedAt = generation;
          owner.error = action + t("结果未知，请先在原项目或其他端核实，切勿重复发送。\n",
            " · Result unknown. Check the original project or another client first. Do not send again.\n") + info;
        } else if (code === "write_not_submitted") {
          owner.error = params.handoff
            ? t(`本轮未投递，请核对连接、草稿和选择。交接正文上限 ${maxHandoffBytes >> 20} MiB，新请求上限 ${maxInputBytes >> 20} MiB。`,
              `Nothing was sent. Check your connection, draft and selection. Allow up to ${maxHandoffBytes >> 20} MiB for the handoff and ${maxInputBytes >> 20} MiB for the new request.`)
            : t("本轮未投递，请核对连接、草稿和选择。转义后完整请求也须符合 1 MiB 限制。",
              "Nothing was sent. Check the connection, draft and selection. The escaped request must also fit within 1 MiB.");
        } else {
          if (profile && (code === "instance_changed" || profileRejected(code))) profile.invalid = true;
          if (profile && !attachment) {
            owner.error = t("恒星首发被拒绝。", "First turn with a star was rejected.") + profileProblem(error);
            return;
          }
          const hint = attachment ? mediaFailure(attachment, failure) : code === "modality_unsupported"
            ? t("请核对模型、已绑定恒星和需要回放的历史附件。", "Check the model, bound star and any attachments that must be replayed.") : "";
          owner.error = [action + t("被拒绝。", " was rejected."), modelHint(code), hint || attachment?.invalid, info].filter(Boolean).join(" ");
        }
        return;
      }
      const { message, unknown } = writeError(error);
      owner.error = unknown ? t(`发送结果未知，请在最近会话或其他端核实，切勿重复发送。\n${message}`,
        `Send result unknown. Check recent conversations or another client. Do not send again.\n${message}`) : message;
      if (unknown) owner.unresolvedAt = session.generation;
    } finally {
      owner.preparingHandoff = false;
      owner.checkingModel = false;
      owner.sending = false;
      update();
      if (paused && current()) pauseForReview(paused, initial);
    }
  }

  function sendDraft(previewOnly: boolean) {
    if (send.disabled) return;
    if (steering.editing) {
      if (!previewOnly) steering.send();
      return;
    }
    const next = nextRequest();
    if (typeof next === "string" || !hasInput(next.input)) return;
    if (/[\uD800-\uDFFF]/u.test(next.input)) {
      draft.error = t("正文包含无效的 Unicode 字符。", "The message contains invalid Unicode.");
      update();
      return;
    }
    if (new TextEncoder().encode(next.input).byteLength > maxInputBytes) {
      draft.error = t("任务正文不能超过 1 MiB，请缩短后再发送。", "Shorten the message to 1 MiB or less before sending.");
      update();
      return;
    }
    if ("prepare" in next) {
      if (document.querySelector("dialog:modal")) {
        draft.error = t("请关闭当前面板，核对草稿后再准备交接。", "Close the current panel and check your draft before preparing a handoff.");
        update();
        return;
      }
      if (previewOnly || retry || next.expected || handoff.reviewing || !automaticHandoff()) handoff.preview(next, draft);
      else void submit(transferTarget(next), next);
    } else if (!previewOnly) void submit(next);
  }
  let composing = false;
  input.addEventListener("compositionstart", () => { composing = true; });
  input.addEventListener("compositionend", () => { composing = false; });
  send.onclick = event => {
    if (!composing && event.detail <= 1) sendDraft(false);
  };
  preview.onclick = () => {
    if (!preview.hidden && !preview.disabled) sendDraft(true);
  };
  input.onkeydown = (event) => {
    if (event.key !== "Enter" || !event.ctrlKey || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    if (!event.repeat) send.click();
  };
  panel.onkeydown = (event) => {
    if (event.isComposing || event.keyCode === 229) return;
    if (event.repeat && event.key === "Enter" && event.target instanceof HTMLButtonElement) event.preventDefault();
    if (event.key !== "Escape" || (event.target as Element).closest("dialog")) return;
    if (settings.matches(":popover-open") && settings.contains(event.target as Node) && !last.open) {
      event.preventDefault();
      showSettings(false);
      manual.focus();
    } else if (last.open && last.contains(event.target as Node)) {
      event.preventDefault();
      last.open = false;
      receipt.focus();
    }
  };

  function closeCancel() {
    const restore = card.contains(document.activeElement);
    target = undefined;
    card.hidden = true;
    cancel.hidden = session.root?.state !== "running";
    if (restore) (cancel.hidden || cancel.disabled ? input : cancel).focus({ preventScroll: true });
  }
  cancel.onclick = () => {
    const { connection, generation, root } = session;
    if (connection.status !== "connected" || !root || !canCancel()) return;
    const { tree_id, run_id } = root;
    target = { tree_id, run_id, generation, instance: connection.negotiated.instance_id };
    identity.textContent = t(`树 ID ${tree_id}\n轮次 ID ${run_id}`, `Tree ID ${tree_id}\nRun ID ${run_id}`);
    card.hidden = false;
    cancel.hidden = true;
    keep.focus({ preventScroll: true });
    card.scrollIntoView({ block: "nearest" });
  };
  keep.onclick = closeCancel;
  card.onkeydown = event => {
    if (event.key !== "Escape" || event.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    closeCancel();
  };
  confirm.onclick = async () => {
    if (!target || !confirmedTarget()) return;
    const { tree_id, run_id } = target;
    closeCancel();
    (session.workflowTree ? cancel : input).focus();
    const request = { run: run_id, message: t("正在请求取消…", "Requesting cancellation…"), blocked: true };
    const owner = draft;
    owner.cancel = request;
    update();
    try {
      await cancel_run({ params: { tree_id, run_id } });
      request.message = t("已请求取消，等待 Core 返回终态。", "Cancellation requested. Waiting for the final status from Core.");
    } catch (error) {
      const { message, unknown } = writeError(error);
      request.blocked = unknown;
      request.message = unknown ? "" : message;
      if (unknown) owner.cancelNotice = t(`取消结果未知，请核实树 ${tree_id} 的轮次 ${run_id}，切勿重复取消。\n${message}`,
        `Cancellation result unknown. Check turn ${run_id} in tree ${tree_id}. Do not cancel again.\n${message}`);
    }
    update();
  };
  return { update, followOutput: () => handoff.update(), watchProfile, modelLinks: picker.links, refreshModels, pinHistory: steering.pinHistory, forgetTree: (tree: string) => {
    profiledTrees.delete(tree);
    drafts.delete(tree);
    for (const blank of drafts.get("")?.values() ?? []) {
      if (blank.sent?.tree_id === tree) delete blank.sent;
    }
  } };
}
