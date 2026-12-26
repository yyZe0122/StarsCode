import { supportsVideoInput, videoMime, supportsMethod } from "./protocol-helpers";
import { openRewind, rewindProblem } from "./rewind";
import { submitOnEnter } from "./submit-key";
import { createDraftStore, type DraftMode } from "./draft-store";
import { isFrozen } from "./edit-queue";
import type { UpdateBlocker } from "./update-target";
import { createRoleChoice, type RoleDraft } from "./role-choice";
import { agentNames, driverAgent, markModel } from "./agent-mark";
import { t } from "./i18n";
import { canDiscover, permittedInspection } from "./discovery-cache";
import { watchInspection } from "./foreground-inspections";
import { effortLabel as levelName, officialEffortDriver } from "./effort";
import { stillReported, verifyOfficialEffort } from "./official-effort";
import { credentialFailure, executableFailure, failureOf, failureSlot } from "./failure";
import { cancel_run, checkHandoffStart, checkRunReceipt, config_get, get_turn_handoff, observedImageInput, start_turn, type RunReceipt } from "./bridge";
import { afterRefusal, confirmation, confirmedFailure, matchesAttempt, nextPreparation, observeReceipt, type Attempt, type PreparedTransfer } from "./handoff-recovery";
import { importStatus } from "./handoff-import";
import { handoffHistory } from "./handoff-history";
import { sameSelection, supportsContinuity, supportsShared } from "./shared-wire";
import { maxHandoffBytes, maxInputBytes } from "./types";
import { createHandoff, EffortUnavailable, prepareTransfer, transferTarget } from "./handoff";
import { hasInputHistory } from "./history";
import { createMediaPicker, imageLimits, mediaFailure, mediaListProblem, stageMedia } from "./media-input";
import { httpProtocol } from "./model-presets";
import { catalogModel, readCatalog, sameModel, sources, type TurnModel } from "./model-candidates";
import { recoveryModels } from "./route-recovery";
import { admission, createModelPicker, turnAction } from "./model-picker";
import { handoffHint } from "./handoff-capabilities";
import { createAgentOptions } from "./agent-options";
import { createTaskOptions } from "./task-options";
import { checkPresetExtras, draftOriginProblem } from "./turn-preset-check";
import { createTurnPresetMenu } from "./turn-preset-menu";
import type { TurnPreset } from "./turn-presets";
import { createProfilePicker } from "./profile-picker";
import { createProfileReader, profileProblem, profileRejected } from "./profiles";
import { cleanedWorktreeHint, workspacePathKey, type ThreadSession } from "./session";
import { iconButton } from "./star-icons";
import { createSteering } from "./steering";
import { antigravityProblem, attachmentProblem, attachmentTarget, automaticStarHint, choices, currentProfile, element, handoffStatus, verifyHandoff, modelHint, nextTurn, permissionSummary, textProblem, uncertainWrites, writeError, type Draft, type Field, type HandoffRequest } from "./turn";
import type { BridgeError, Failure, GetCommandReceiptParams, HandoffContinuity, Negotiated, RootView, RunParams, StartTurnParams, TreeEvent } from "./types";

function issue(message: string, error: unknown) {
  const failure = failureOf(error);
  return failure ? { message, failure } : message;
}
import "./composer.css";

// A terminal event can precede a cancellation receipt. Keep its request ID
// available for verification even after the running controls disappear.
type ComposerDraft = Draft & RoleDraft & {
  preset?: Pick<TurnPreset, "role" | "child" | "star"> & { target: Draft["edits"]["model"] | Draft["profile"] };
  presetProblem?: string;
  submittingInput?: { value: string };
  picked?: { edit: { value: string }; configured: boolean; continuity?: HandoffContinuity; ack?: Negotiated; version?: number };
  inferredDriver?: { value: string };
  cancelNotice?: {
    message: string; failure: Failure | undefined; request: NonNullable<Draft["cancel"]>;
    query?: RunReceipt; checking?: boolean; checked?: boolean;
  };
  checkingModel?: boolean;
  preparingHandoff?: boolean;
  handoffPending?: boolean;
  unresolvedHandoff?: Omit<Attempt, "run"> & {
    query: GetCommandReceiptParams; grants: string; previous: string; checking?: boolean; run?: string;
    edits: Draft["edits"]; effort: Draft["effort"];
  };
  recovery?: { node: HTMLElement; current(): boolean; takeover?: boolean };
  inherited?: TurnModel;
  readOnlyReason?: { message: string; failure: Failure | undefined };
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
  const sendStatus = element("button", "", "quiet send-status");
  const receipt = element("summary", t("最近一次发送回执", "Last send receipt"));
  const sentIds = element("p", "", "hint");
  const sent = element("p", "", "sent");
  last.append(receipt, sentIds, sent);

  const models = element("div", "", "model-choice");
  const active = element("p", "", "hint");
  const planned = element("p");
  const restore = element("button", t("撤销换模", "Undo model change"), "quiet restore-model");
  const manual = iconButton(element("button", "", "quiet icon task-options-trigger"), "tune", t("Agent 选项", "Agent options"));
  manual.id = "task-options";
  const settings = element("section", "", "turn-settings");
  settings.id = "turn-settings";
  settings.popover = "auto";
  settings.tabIndex = -1;
  settings.setAttribute("aria-label", manual.title);
  manual.popoverTargetElement = settings;
  manual.setAttribute("aria-controls", settings.id);
  manual.setAttribute("aria-haspopup", "dialog");
  const modelPage = element("section", "", "agent-model");
  const note = element("p", "", "hint");
  const fields = element("div", "", "choices");
  const reset = element("button", t("清除本轮选择", "Clear this turn’s choices"), "quiet");
  reset.title = t("清除主模型、强度、临时子任务模型、恒星和职责选择，保留正文、附件和临时提示词。",
    "Clear model, effort, temporary subtask model, star and role choices. Keep the message, attachments and temporary prompt.");
  const labels = { driver: t("后端", "Driver"), model: t("完整模型引用", "Full model reference"), provider: t("实例 ID 校验", "Verify instance ID"), role: t("主任务职责", "Main task role") };
  const input = element("textarea");
  input.id = "draft";
  input.rows = 2;
  input.autocomplete = "off";
  const controls = {
    input, driver: select("native", "codex", "claude", "acp"), model: field("provider/model"),
    provider: field(t("由模型前缀填入", "Filled from model prefix")),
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
  for (const key of ["driver", "provider", "model"] as const) {
    const label = element("label", labels[key]);
    label.append(controls[key]);
    advancedFields.append(label);
  }
  fields.append(roleField, advanced);
  const bindingDetails = element("details");
  const heading = element("summary");
  bindingDetails.append(heading, active, planned);
  const roleActions = element("div", "", "line role-actions");
  advanced.append(note);

  function hideOptions() {
    if (settings.matches(":popover-open")) settings.hidePopover();
  }
  // Keep the local template receipt even if a later connection lacks the model catalog.
  const profiledTrees = new Set<string>();
  function pickedModel(edit: { value: string }, item: NonNullable<TurnModel["item"]>) {
    const { connection } = session;
    const continuity = item.capabilities.continuity;
    return { edit, configured: item.configured !== false, ...(connection.status === "connected" && continuity
      && supportsContinuity(connection.negotiated) && { continuity, ack: connection.negotiated, version: catalog }) };
  }
  function selectedContinuity(owner: ComposerDraft) {
    const { connection } = session;
    const { picked } = owner;
    if (connection.status === "connected" && picked && picked.edit === owner.edits.model && picked.ack === connection.negotiated
      && picked.version === catalog && supportsContinuity(picked.ack)) return picked.continuity;
  }
  const picker = createModelPicker(session, () => draft, profiledTrees, input, ({ driver, model, provider, effort }, item) => {
    const takeover = draft.recovery?.takeover && draft.recovery.current();
    delete draft.effort;
    draft.inferredDriver = draft.edits.driver = { value: driver };
    draft.edits.model = { value: model };
    draft.picked = pickedModel(draft.edits.model, item);
    draft.edits.provider = { value: provider };
    if (effort) {
      draft.effort = { driver, model, value: effort, ...(item.effortSource && { source: item.effortSource }) };
      rememberOptions(driver, model, item.efforts ?? []);
    }
    if (takeover) draft.takeover = true;
    edited();
  }, () => {
    agentOptions.open("model");
    advanced.open = true;
    (controls.model.disabled ? advanced.querySelector("summary")! : controls.model).focus();
  }, () => main?.binding, () => {
    delete draft.effort;
    edited();
  }, message => {
    if (draft.unresolvedAt === undefined) draft.error = message;
    update();
  }, () => !!draft.recovery?.takeover && draft.recovery.current());
  picker.trigger.onclick = () => {
    hideOptions();
    if (main?.message) refreshMain(true);
  };
  picker.option.onclick = () => { if (main?.message) refreshMain(true); };
  const roles = createProfilePicker(session, panel, () => draft, edited, watchProfile, input);
  roles.trigger.onclick = () => {
    if (picker.menu.matches(":popover-open")) picker.menu.hidePopover();
    agentOptions.dismiss();
    roles.open();
  };
  const taskOptions = createTaskOptions(session, () => draft, edited, roles, settings, manual);
  const presets = createTurnPresetMenu(session, {
    owner: () => draft,
    version: () => catalog + viewGeneration,
    profiled: () => profiledTrees.has(session.selectedTree),
    takingOver: () => !!draft.takeover || !!draft.recovery?.takeover && draft.recovery.current(),
    available: () => inAgentPanel() && !panel.hidden && !isFrozen() && !settingsPanel.open && !steering.editing
      && !picker.menu.matches(":popover-open") && !document.querySelector("dialog:modal")
      && !session.workflowTree && !session.deleteBlocked && !session.loading && (!session.selectedTree || session.caughtUp)
      && !draft.readOnlyReason && !draft.sending && draft.unresolvedAt === undefined && !attachments.checking
      && !draft.roleRegistration?.pending && !handoff.reviewing && !session.worktreeCleaned && !session.root?.archived_at,
    apply(preset, { next, item }) {
      clearTurnChoices();
      Object.assign(draft.edits, next.edits);
      if (next.takeover) draft.takeover = true;
      if (next.profile) draft.profile = next.profile;
      if (next.subagent_model) draft.subagent_model = next.subagent_model;
      if (item) {
        draft.picked = pickedModel(draft.edits.model!, item);
        draft.inferredDriver = draft.edits.driver!;
        if (next.effort) {
          draft.effort = next.effort;
          rememberOptions(item.driver, item.model, item.efforts);
        }
      }
      draft.preset = { target: next.edits.model ?? next.profile, ...(preset.role && { role: preset.role }),
        ...(next.profile && preset.star?.origin && { star: { ref: next.profile.ref, origin: preset.star.origin } }),
        ...(preset.child && { child: preset.child }) };
      edited();
    },
    failed(message) {
      draft.presetProblem = message;
      update();
    },
  });
  const modelField = element("div", "", "turn-model-field");
  modelField.append(element("strong", t("主模型与强度", "Main model and effort")), picker.option);
  modelPage.append(modelField, taskOptions.stars, fields, roleActions, bindingDetails);
  const presetPage = element("section");
  presetPage.append(presets.root);
  const agentOptions = createAgentOptions(settings, manual, {
    model: modelPage, prompt: taskOptions.temporary, subtasks: taskOptions.subtasks, presets: presetPage,
  }, () => inAgentPanel() && !panel.hidden && !panel.inert && !manual.disabled && !models.hidden && !actions.hidden,
    taskOptions.updateChild);
  const profileModel = element("button", "", "quiet profile-model");
  profileModel.popoverTargetElement = settings;
  profileModel.onclick = () => {
    agentOptions.select("model");
    bindingDetails.open = true;
  };
  picker.trigger.dataset.visualHint = "";
  models.append(picker.trigger, profileModel, manual);
  roleActions.append(restore, reset);

  const editor = element("div", "", "editor");
  const recipient = element("span", "", "turn-recipient");
  const cleaned = element("p", cleanedWorktreeHint, "cleaned-worktree");
  cleaned.setAttribute("role", "status");
  const drop = element("div", t("松开以添加附件", "Drop to add files"), "image-drop");
  drop.hidden = true;
  const notices = element("div", "", "turn-notices");
  notices.id = "turn-notices";
  notices.hidden = true;
  const activity = element("div", "", "activity");
  const messages = element("div", "", "messages");
  messages.id = "turn-messages";
  messages.popover = "auto";
  const noticeLabel = t("发送提示与回执", "Send details and receipts");
  messages.setAttribute("aria-label", noticeLabel);
  const expand = element("button", "", "quiet notice-summary");
  const summary = element("span");
  summary.setAttribute("role", "status");
  expand.append(summary);
  expand.popoverTargetElement = messages;
  sendStatus.popoverTargetElement = messages;
  sendStatus.setAttribute("aria-controls", messages.id);
  sendStatus.onclick = () => { last.open = !last.hidden; };
  expand.setAttribute("aria-controls", messages.id);
  expand.setAttribute("aria-label", noticeLabel);
  expand.setAttribute("aria-describedby", "notice-summary");
  summary.id = "notice-summary";
  const hint = element("p", "", "hint");
  const feedback = element("p", "", "feedback");
  const sendFailure = failureSlot();
  const cancelFailure = failureSlot();
  const actions = element("div", "", "actions");
  const check = element("button");
  const previewLabel = t("预览与编辑", "Preview and edit");
  const preview = element("button", previewLabel, "quiet preview-handoff");
  const stopLabel = t("取消当前整轮", "Cancel entire turn");
  const workflowCancel = element("button", stopLabel, "danger-outline");
  const sendGroup = element("div", "", "send-group");
  const cancel = element("button", "", "danger stop");
  let drainOutput: (() => void) | undefined;
  cancel.title = stopLabel;
  cancel.setAttribute("aria-label", stopLabel);
  cancel.append(icon("M6 6h12v12H6z"));
  const send = element("button", "", "primary send");
  send.append(icon("M12 20V4m-7 7 7-7 7 7"));
  sendGroup.append(cancel, send);
  const draftStore = createDraftStore(session);
  function saveDraft(immediate = false) {
    if (session.root?.archived_at) return;
    draftStore.save(draftMode, session.workspace, session.selectedTree, draft.edits.input?.value ?? "", immediate);
  }
  const steering = createSteering(session, input, update, () => saveDraft(true));
  hint.setAttribute("role", "status");
  hint.id = "turn-hint";
  feedback.setAttribute("role", "status");
  feedback.tabIndex = 0;
  const recovery = element("div", "", "turn-recovery");
  const limit = element("p", "", "feedback");
  limit.setAttribute("role", "status");
  const handoff = createHandoff(session, input, submit, currentHash, error => {
    if (!recover(draft, error)) return false;
    update();
    return true;
  });
  const recheck = element("button", t("核实投递", "Check delivery"), "quiet");
  recheck.hidden = true;
  let catalog = 0;
  let retry: { request: HandoffRequest; initial: PreparedTransfer | undefined; valid: () => boolean } | undefined;
  let delivery: {
    root: RootView; ack: Negotiated; instance: string; generation: number; hash: string | undefined; notice: string;
    target?: { driver: string; model: string };
    finalCodex?: boolean; historyFailed?: boolean;
    state: "checking" | "unknown" | "unsent" | "recorded"; restore?: () => void; failure?: Failure;
  } | undefined;
  roleActions.append(handoff.details);
  function mediaLocked() {
    return session.worktreeCleaned || steering.editing || session.deleteBlocked || session.workflowTree || !!session.root?.archived_at || !!draft.readOnlyReason
      || !!draft.sending || draft.unresolvedAt !== undefined || !!retry || handoff.reviewing
      || session.root?.handoff_state === "unconfirmed" && delivery?.state !== "unsent";
  }
  const mainPanel = document.querySelector("main")!;
  let viewGeneration = 0;
  let focusGeneration = 0;
  function inAgentPanel() {
    return mainPanel.dataset.panel === "agent";
  }
  // A workbench switch does not require a session event. Repaint any
  // thumbnails whose previous decode was cancelled when leaving the view.
  new MutationObserver(() => { if (inAgentPanel()) update(); }).observe(mainPanel, { attributeFilter: ["data-panel"] });
  const settingsPanel = document.querySelector<HTMLDialogElement>("#settings-panel")!;
  new MutationObserver(() => { if (settingsPanel.open) stopDiscovery(); else if (inAgentPanel()) update(); })
    .observe(settingsPanel, { attributeFilter: ["open"] });
  let discovery: { ack: Negotiated; key: string; dispose(): void } | undefined;
  function stopDiscovery() {
    discovery?.dispose();
    discovery = undefined;
    picker.trigger.removeAttribute("aria-busy");
  }
  function inspectModel(driver?: string, model?: string) {
    const { connection, generation, selectedTree, root } = session;
    const id = model?.split("/", 1)[0];
    if (!id || !model?.includes("/") || !driver || !inAgentPanel() || settingsPanel.open || models.hidden || actions.hidden
      || connection.status !== "connected" || !permittedInspection(connection.negotiated, "models", driver)
      || selectedTree && (!session.caughtUp || root?.handoff_state === "pending" || root?.handoff_state === "unconfirmed")
      || controls.provider.value && controls.provider.value !== id
      || draft.edits.model && draft.picked?.edit !== draft.edits.model) return stopDiscovery();
    const ack = connection.negotiated;
    const basis = !selectedTree && !draft.edits.model && !draft.profile && main?.binding ? main.binding.basis : "active";
    const key = JSON.stringify([ack.instance_id, generation, catalog, driver, id, basis]);
    if (discovery?.ack === ack && discovery.key === key) return;
    stopDiscovery();
    const current = () => discovery?.key === key && connection === session.connection && generation === session.generation
      && !settingsPanel.open && inAgentPanel();
    const watch = watchInspection({ ack, id, driver, basis, current }, "models", state => {
      picker.trigger.setAttribute("aria-busy", String(state.status === "pending"));
      // Repaint open choices and effort evidence without editing the draft or
      // expiring a handoff confirmation.
      queueMicrotask(() => { if (current()) update(); });
    });
    discovery = { ack, key, dispose: watch.dispose };
    void watch.refresh();
  }
  const attachments = createMediaPicker(() => {
    const { workspace, selectedTree, generation, connection } = session;
    const owner = draft;
    const { revision } = owner;
    const view = viewGeneration;
    if (connection.status !== "connected" || mediaLocked() || !inAgentPanel()) return;
    const ack = connection.negotiated;
    return {
      ack,
      current: () => draft === owner && session.generation === generation && viewGeneration === view && inAgentPanel()
        && session.workspace === workspace && session.selectedTree === selectedTree && session.connection === connection
        && connection.negotiated === ack && !mediaLocked(),
      unchanged: () => draft.revision === revision,
      problem: item => attachmentProblem(session, owner, item, main?.binding),
    };
  }, items => {
    if (mediaLocked() || !inAgentPanel()) return;
    if (items.length) draft.attachment = items;
    else delete draft.attachment;
    edited();
  }, input, update, icon("M20.5 11.2 11 20.7a6 6 0 0 1-8.5-8.5l10-10a4 4 0 0 1 5.7 5.7l-9.4 9.4a2 2 0 0 1-2.8-2.8l8.7-8.7"));
  let dragDepth = 0;
  function leaveEditor() {
    dragDepth = 0;
    drop.hidden = true;
  }
  function fileDrag(event: DragEvent) {
    return event.dataTransfer?.types.includes("Files") && !(event.target as Element).closest("[popover]");
  }
  editor.ondragenter = event => {
    if (!fileDrag(event)) return;
    event.preventDefault();
    dragDepth++;
    drop.hidden = attachments.pick.disabled;
  };
  editor.ondragover = event => {
    if (!fileDrag(event)) return;
    event.preventDefault();
    event.dataTransfer!.dropEffect = attachments.pick.disabled ? "none" : "copy";
  };
  editor.ondragleave = event => {
    // On cancellation the drag data may already be unavailable.
    if (dragDepth && !(event.target as Element).closest("[popover]") && --dragDepth === 0) leaveEditor();
  };
  editor.ondrop = event => {
    leaveEditor();
    if (!fileDrag(event)) return;
    event.preventDefault();
    if (!attachments.pick.disabled) attachments.receive(Array.from(event.dataTransfer!.files));
  };
  window.addEventListener("dragend", leaveEditor);
  window.addEventListener("drop", leaveEditor);
  window.addEventListener("blur", leaveEditor);
  window.addEventListener("keydown", event => { if (event.key === "Escape") leaveEditor(); });
  window.addEventListener("pagehide", attachments.reset);
  input.onpaste = event => {
    if (!event.clipboardData) return;
    const files = Array.from(event.clipboardData.items).filter(item => item.kind === "file");
    if (!files.length) return;
    event.preventDefault();
    attachments.receive(files.map(item => item.getAsFile()));
  };
  const archive = element("div", "", "project-records");
  archive.append(workflowRecords, mediaRecords);
  document.getElementById("activity-panel")!.append(archive);
  const mediaStatus = attachments.row.querySelector<HTMLElement>(".image-status")!;
  const compress = attachments.row.querySelector<HTMLButtonElement>(".image-compress")!;
  activity.append(recheck, check, compress);
  messages.append(feedback, sendFailure.host, cancelFailure.host, mediaStatus, hint, last);
  notices.append(sendStatus, expand, activity, messages);
  actions.append(attachments.pick, models, steering.toggle, sendGroup, picker.menu);
  editor.append(steering.strip, attachments.row, input, recipient, actions, drop);
  const card = element("div", "", "cancel-run");
  card.hidden = true;
  card.setAttribute("role", "group");
  card.setAttribute("aria-label", t("确认取消整轮", "Confirm cancellation"));
  const keep = element("button", t("返回 · Esc", "Back · Esc"), "quiet");
  const confirm = element("button", "", "danger");
  card.append(confirm, keep);
  document.getElementById("turn-tools")!.append(preview, workflowCancel, card);
  panel.append(notices, cleaned, limit, recovery, editor, settings);
  panel.hidden = true;
  document.getElementById("compose-stage")!.append(panel);

  // A transient disconnect keeps the last handshake's editor. A new mode gets
  // its own draft objects, including the guidance attached to each owner.
  const drafts: Record<DraftMode, Map<string, Map<string, ComposerDraft>>> = {
    disconnected: new Map(), persistent: new Map(), ephemeral: new Map(),
  };
  let draftMode: DraftMode = "disconnected";
  let draftConnection: ThreadSession["connection"] | undefined;
  function draftsFor(mode: DraftMode, tree: string) {
    let group = drafts[mode].get(tree);
    if (!group) {
      group = new Map<string, ComposerDraft>();
      drafts[mode].set(tree, group);
    }
    return group;
  }
  const names = Object.keys(controls) as (keyof typeof controls)[];
  let draft: ComposerDraft;
  let target: (RunParams & { generation: number; workspace: string; instance: string; connection: ThreadSession["connection"] }) | undefined;
  let main: { current(): boolean; binding?: TurnModel; message: string; failure?: Failure | undefined } | undefined;

  // The model catalog does not identify HTTP protocols. Read only local
  // configuration for the selected instance, never infer it from model IDs.
  let imageConfig: {
    draft: ComposerDraft; provider: string; ack: Negotiated; checking: boolean; protocol?: string; revision?: string;
  } | undefined;
  let limits = imageLimits(undefined);
  function updateImageLimits(ack?: Negotiated) {
    const { driver, provider } = attachmentTarget(session, draft, main?.binding);
    if (!ack || !supportsMethod(ack, "config_get") || !provider ||
        !(driver === "acp" || driver === "native" && draft.attachment && !videoMime(draft.attachment[0].file.type))) {
      imageConfig = undefined;
    } else if (imageConfig?.provider !== provider || imageConfig.ack !== ack || imageConfig.draft !== draft) {
      const request = imageConfig = { draft, provider, ack, checking: true };
      void config_get({ params: { provider_id: provider } }).then(view => {
        if (imageConfig !== request || view.state !== "editable" || view.provider?.id !== provider) return;
        if (view.provider.options) imageConfig.protocol = httpProtocol(view.provider);
        if (view.provider.acp_profile === "local-command") imageConfig.revision = view.saved_revision;
      }, () => {
        // The saved declaration can be unavailable on a frozen session.
        // Keep the general ceiling and let Core check the bound protocol.
      }).finally(() => {
        if (imageConfig !== request) return;
        imageConfig.checking = false;
        update();
      });
    }
    const acp = imageConfig?.revision ? observedImageInput(imageConfig.ack, session.workspace, imageConfig.provider, imageConfig.revision) : undefined;
    limits = imageLimits(ack, driver, imageConfig?.protocol, acp);
  }

  async function verifyImageLimits(owner: ComposerDraft, ack: Negotiated, current: () => boolean) {
    const { driver, provider } = attachmentTarget(session, owner, main?.binding);
    const items = owner.attachment;
    if (!items?.length) return true;
    if (supportsMethod(ack, "config_apply") && provider
      && (driver === "acp" || driver === "native" && !videoMime(items[0].file.type))) {
      const request: NonNullable<typeof imageConfig> = { draft: owner, provider, ack, checking: true };
      imageConfig = request;
      try {
        const view = await config_get({ params: { provider_id: provider } });
        if (!current() || imageConfig !== request) return false;
        if (view.state === "editable" && view.provider?.id === provider) {
          if (view.provider.options) request.protocol = httpProtocol(view.provider);
          if (view.provider.acp_profile === "local-command") request.revision = view.saved_revision;
        }
      } catch {
        if (!current() || imageConfig !== request) return false;
      } finally {
        if (imageConfig === request) imageConfig.checking = false;
      }
      const acp = request.revision ? observedImageInput(ack, session.workspace, provider, request.revision) : undefined;
      limits = imageLimits(ack, driver, request.protocol, acp);
    } else {
      updateImageLimits(ack);
    }
    const problem = mediaListProblem(items, ack, limits);
    if (problem) {
      owner.error = problem;
      update();
      return false;
    }
    return current();
  }

  // This is a display default, never a draft edit. In particular, it must
  // neither exclude a profile nor be carried over to a continuation.
  function refreshMain(force = false) {
    const { workspace, selectedTree, connection, generation } = session;
    if (!workspace || selectedTree || session.worktreeCleaned || connection.status !== "connected" || !connection.negotiated.capabilities.includes("profiles")) {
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
      main = binding ? { current, binding, message: "" } : { current, message: t("未找到主模型，请在 Agent 选项的「默认分配」中设置或选择本次模型。",
        "No main model found. Set one under Agent options → Default assignments or choose a model for this turn.") };
      update();
    }, error => {
      if (!current()) return;
      main = { current, failure: failureOf(error), message: t("主模型读取失败，请重新打开模型目录或手填后端和完整引用。",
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
    const allowed = caps && caps.includes("core") && caps.includes("profiles")
      && !locked && (!selectedTree || root?.effort_locked === false) && driver && model.includes("/")
      && (!draft.edits.provider || model.split("/", 1)[0] === draft.edits.provider.value);
    if (selected.source) {
      return !allowed || selected.driver !== driver || selected.model !== model || connection.status !== "connected"
        || selected.source.ack !== connection.negotiated || !stillReported(selected.source, driver, model, selected.value);
    }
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
    const inherited = root?.selection.role ?? "general";
    const syncing = !!selectedTree && (!session.caughtUp || root?.tree_id !== selectedTree);
    if (roleMenu && (locked || syncing || !roleMenu.current())) {
      roleMenu.choice.close();
      roleMenu = undefined;
    }
    if (locked || syncing || connection.status !== "connected" || !connection.negotiated.capabilities.includes("core")) {
      roleSlot.textContent = draft.edits.role?.value ?? (syncing ? t("待核实", "Unverified") : inherited);
      return;
    }
    if (!roleMenu) {
      const owner = draft;
      const current = () => draft === owner && connection === session.connection && generation === session.generation
        && workspace === session.workspace && selectedTree === session.selectedTree && !session.workflowTree && !session.deleteBlocked
        && (!selectedTree || session.caughtUp && root?.selection === session.root?.selection)
        && !draft.profile && connection.negotiated.capabilities.includes("core");
      const choice = createRoleChoice({
        workspace, objectId: "composer:" + (selectedTree || "new"),
        ack: connection.negotiated, owner, current, value: () => owner.edits.role?.value ?? inherited, label: labels.role,
        onPick(role) {
          if (!current() || role === "web") return;
          if (role === inherited) delete owner.edits.role;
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
    taskOptions.clearChild();
    if (draft) delete draft.recovery;
    imageConfig = undefined;
    if (delivery) delete delivery.restore;
    handoff.invalidate();
    retry = undefined;
    options = undefined;
    if (picker.menu.matches(":popover-open")) picker.menu.hidePopover();
    refreshMain(true);
    update();
  }

  let editGeneration = 0;
  function edited() {
    editGeneration++;
    if (draft.profile || draft.subagent_model || choices.some(key => draft.edits[key])) delete draft.presetProblem;
    retry = undefined;
    delete draft.recovery;
    delete draft.skip_history_media;
    roleMenu?.choice.close();
    // Clearing a previously empty field after editing is still a new draft.
    draft.revision = (draft.revision ?? 0) + 1;
    if (draft.unresolvedAt === undefined) delete draft.error;
    update();
  }

  function nextRequest() {
    if (session.worktreeCleaned) return cleanedWorktreeHint;
    if (session.deleteBlocked) return t("正在确认删除结果，草稿和下一轮选择暂时只读。",
      "Checking the deletion result. Your draft and next-turn settings are read-only.");
    if (session.root?.archived_at) return t("此会话已归档，请先恢复后再发送或编辑。",
      "Restore this conversation from the archive before sending or editing.");
    if (draft.readOnlyReason) return draft.readOnlyReason.message;
    const presetProblem = draft.presetProblem || draftOriginProblem(session, draft);
    if (presetProblem) return presetProblem;
    if (session.root?.handoff_state === "unconfirmed" && delivery?.state !== "unsent") return delivery?.state === "checking"
      ? t("正在核实原交接回执…", "Checking the original handoff receipt…") : modelHint("handoff_delivery_unconfirmed");
    if (draft.preparingHandoff) return t("正在准备交接文字…", "Preparing conversation text for handoff…");
    if (draft.checkingModel) return t("正在核对模型…", "Checking model…");
    if (bindingCheck?.()) return t("正在核对模型后端…", "Checking the model driver…");
    if (pickedTarget(draft) && session.connection.status === "connected"
        && !session.connection.negotiated.capabilities.includes("profiles")) {
      return t("缺少模型目录权限，无法复核已选模型。请重连或撤销换模。",
        "Cannot verify the selected model without catalog access. Reconnect or undo the model change.");
    }
    const next = nextTurn(session, draft, profiledTrees.has(session.selectedTree), main?.binding,
      automaticHandoff() && !["kimi-code", "unknown"].includes(session.currentAgent)
        && selectedContinuity(draft)?.resume.reason === "resume_unavailable");
    if (typeof next !== "string" && retry?.valid()) return retry.request;
    if (typeof next !== "string" && !draft.profile && !draft.edits.model && main?.message) return main.message;
    if (typeof next === "string" || !draft.attachment || session.connection.status !== "connected") return next;
    if (imageConfig?.checking) return t("正在核对图片上限…", "Checking image limits…");
    return mediaListProblem(draft.attachment, session.connection.negotiated, limits) || next;
  }

  function hasInput(text: string) {
    return !!draft.attachment || /\P{White_Space}/u.test(text);
  }

  // Known stars go straight to review. For a cold tree the Core probe
  // decides whether shared history is available before anything is sent.
  function automaticHandoff() {
    return !profiledTrees.has(session.selectedTree) && !session.workflowTree
      && session.connection.status === "connected" && supportsShared(session.connection.negotiated);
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
    const { root, connection } = session;
    return connection.status === "connected" && supportsMethod(connection.negotiated, "cancel_run")
      && !session.deleteBlocked && session.caughtUp && root?.state === "running" && root.tree_id === session.selectedTree
      && !root.cancelRequests?.has(root.tree_id) && !Array.from(draftsFor(draftMode, root.tree_id).values())
        .some(owner => owner.cancel?.run === root.run_id && owner.cancel.blocked);
  }

  function renderStop() {
    const running = !panel.hidden && session.root?.state === "running";
    workflowCancel.hidden = !running || !session.workflowTree || !!target;
    cancel.hidden = !running || session.workflowTree;
    cancel.disabled = workflowCancel.disabled = !!target || !canCancel();
    send.hidden = !cancel.hidden && (!steering.editing || send.disabled && !steering.sending);
    cancel.className = send.hidden ? "danger stop" : "danger-outline stop compact";
    const cancelling = running && session.caughtUp && (!!session.root?.cancelRequests?.has(session.root.tree_id)
      || !!draft.cancel?.blocked && draft.cancel.run === session.root?.run_id && draft.cancelNotice?.request !== draft.cancel);
    cancel.setAttribute("aria-busy", String(cancelling));
    workflowCancel.classList.toggle("sc-busy", cancelling);
  }

  function confirmedTarget() {
    const { connection, generation, root } = session;
    return target && !card.hidden && connection.status === "connected"
      && target.connection === connection && target.workspace === session.workspace && target.instance === connection.negotiated.instance_id && target.generation === generation
      && target.tree_id === root?.tree_id && target.run_id === root.run_id && canCancel();
  }

  function mustReopen() {
    return !!session.selectedTree && (!session.caughtUp ||
      (draft.unresolvedAt !== undefined ? draft.unresolvedAt === session.generation : !!draft.cancel));
  }

  function update(event?: TreeEvent) {
    const { workspace, selectedTree, root, connection, workflowTree } = session;
    if (draftConnection !== connection) {
      hideOptions();
      draftConnection = connection;
      if (connection.status === "connected") {
        draftMode = connection.negotiated.mode;
        draftStore.flush();
      }
    }
    const profiled = profiledTrees.has(selectedTree);
    handoff.update(event?.type === "handoff.compacted", profiled);
    picker.update();
    refreshMain();
    panel.hidden = !workspace || connection.status === "closed";
    if (panel.hidden) {
      stopDiscovery();
      agentOptions.presets(false);
      leaveEditor();
      attachments.reset();
      if (draft) steering.render(draft, event);
      if (draft) roles.update();
      hideOptions();
      notices.hidden = preview.hidden = workflowCancel.hidden = true;
      if (target) closeCancel();
      if (messages.matches(":popover-open")) messages.hidePopover();
      return;
    }
    const group = draftsFor(draftMode, selectedTree);
    const workspaceKey = workspacePathKey(workspace);
    let current = group.get(workspaceKey);
    if (!current) {
      // Detach the previous editor's value before hydrating a new owner.
      if (draft) input.value = "";
      const text = input.value || (!workflowTree && !root?.archived_at && draftStore.read(workspace, selectedTree));
      current = { edits: text ? { input: { value: text } } : {} };
      group.set(workspaceKey, current);
    }
    if (draft !== current) {
      leaveEditor();
      attachments.reset();
      draft = current;
      last.open = false;
      hideOptions();
      if (messages.matches(":popover-open")) messages.hidePopover();
    }
    if (target && !confirmedTarget()) closeCancel();
    if (target) describeCancel();
    checkDelivery(event);
    if (root && session.caughtUp) draft.handoffPending = root.handoff_state === "unconfirmed" && delivery?.state !== "unsent"
      || delivery?.state === "checking" || delivery?.state === "unknown" || !!delivery?.restore;
    if (retry && !retry.valid()) retry = undefined;
    steering.render(draft, event);
    const guiding = steering.editing;
    for (const name of names) {
      const value = guiding && name === "input" ? steering.value : draft.edits[name]?.value ?? "";
      if (controls[name].value !== value) controls[name].value = value;
    }
    const selected = choices.filter((name) => draft.edits[name]);
    const stagedRole = !!draft.profile;
    roles.update();
    cleaned.hidden = !session.worktreeCleaned;
    if (workflowTree || guiding || session.worktreeCleaned) hideOptions();
    // A cold tree can be identified after a user has already typed a draft.
    // Keep that text copyable without offering a normal turn.
    editor.hidden = (workflowTree || session.worktreeCleaned) && !draft.edits.input && !draft.attachment;
    actions.hidden = workflowTree || session.worktreeCleaned;
    models.hidden = attachments.pick.hidden = guiding;
    editor.classList.toggle("guiding", guiding);
    updateGuidanceLayout();
    picker.trigger.hidden = fields.hidden = reset.hidden = false;
    roleField.hidden = stagedRole;
    profileModel.hidden = !stagedRole;
    heading.textContent = stagedRole ? t("恒星预检与绑定详情", "Star preflight and binding details") : t("绑定详情", "Binding details");
    const capable = connection.status !== "connected" || connection.negotiated.capabilities.includes("core");
    antigravity.disabled = connection.status !== "connected" || !!antigravityProblem(connection.negotiated);
    // Keep the confirmed draft copyable, but do not accept edits a late
    // delete receipt would discard. The lock follows this tree across views.
    const deleting = session.worktreeCleaned || session.deleteBlocked || !!root?.archived_at;
    if (deleting && draft.sending) draft.revision = (draft.revision ?? 0) + 1;
    const video = draft.attachment && videoMime(draft.attachment[0].file.type);
    const mediaDriver = attachmentTarget(session, draft, main?.binding).driver;
    const canVideo = (!mediaDriver || mediaDriver === "native") && connection.status === "connected" && supportsVideoInput(connection.negotiated);
    const mediaAck = connection.status === "connected" ? connection.negotiated : undefined;
    updateImageLimits(mediaAck);
    attachments.render(guiding ? [] : draft.attachment ?? [], mediaAck, mediaLocked(), canVideo ? "both" : "image", limits);
    attachments.pick.setAttribute("aria-busy", String(attachments.checking));
    if (attachments.pick.disabled) leaveEditor();
    input.readOnly = deleting || workflowTree;
    const waiting = draft.unresolvedAt !== undefined;
    const awaiting = root?.handoff_state === "pending" || root?.handoff_state === "unconfirmed" && delivery?.state !== "unsent";
    const uncertain = waiting || root?.handoff_state === "unconfirmed" && awaiting;
    const locked = deleting || workflowTree || waiting || awaiting;
    manual.disabled = locked;
    picker.trigger.disabled = picker.option.disabled = manual.disabled;
    taskOptions.update(locked || !!draft.sending);
    presets.update(locked || !!draft.sending || guiding);
    agentOptions.presets(!presets.root.hidden);
    if ((locked || guiding) && picker.menu.matches(":popover-open")) picker.menu.hidePopover();
    for (const name of ["driver", "model", "provider"] as const) {
      controls[name].disabled = locked || !capable;
    }
    updateRole(locked || stagedRole || guiding || !!draft.sending);
    reset.disabled = locked || !!draft.sending || !(selected.length || draft.effort || draft.profile || draft.subagent_model
      || draft.preset || draft.presetProblem || presets.checking);
    const staged = controls.model.value || controls.driver.value || controls.provider.value;
    restore.hidden = !staged || workflowTree;
    restore.disabled = locked;
    const binding = draft.profile?.automatic ? undefined : draft.profile ?? main?.binding;
    if (main?.binding && !selectedTree) draft.inherited = main.binding;
    const source = root?.selection;
    const driver = controls.driver.value || source?.driver || (controls.model.value ? "native" : binding?.driver);
    const reference = controls.model.value || (selectedTree ? source?.model : binding?.model);
    // A preset may use evidence already in the picker. Applying it should
    // never start discovery against another account or local program.
    if (locked || draft.preset?.target && draft.preset.target === (draft.edits.model ?? draft.profile)) stopDiscovery();
    else inspectModel(driver, reference);
    const staleEffort = updateEffort(driver, reference ?? "", workflowTree);
    const recheckEffort = staleEffort && connection.status === "connected" && draft.effort?.source?.ack === connection.negotiated
      && canDiscover(connection.negotiated);
    const model = reference ?? (selectedTree ? t("等待同步", "Waiting for sync")
      : main?.message ? t("待核对", "Needs review") : t("Core 默认", "Core default"));
    const { trigger, label } = picker;
    const origin = !controls.model.value && !draft.profile && main?.binding ? sources[main.binding.basis] : "";
    const prefix = selectedTree ? t("下一轮", "Next turn") : staged ? t("本次", "This turn") : t("主模型", "Main model");
    const display = controls.model.value || (draft.profile?.automatic ? t("自动选择", "Automatic") : draft.profile?.model || model);
    const name = display.slice(display.indexOf("/") + 1) || display;
    // A previous turn's unlocked effort may have been a one-turn override.
    const effortLabel = draft.effort ? staleEffort ? draft.effort.value + t(" · 待核实", " · Unverified") : levelName(draft.effort.driver, draft.effort.value)
      : draft.profile?.effort && !draft.profile.automatic && !controls.model.value ? levelName(draft.profile.driver, draft.profile.effort)
      : root?.effort_locked && root.effort && source?.driver === driver && source?.model === reference ? levelName(root.selection.driver, root.effort) : "";
    show(label, name);
    show(picker.level, effortLabel);
    show(picker.option, [display, effortLabel].filter(Boolean).join(" · "));
    const agent = !staged && source ? session.currentAgent
      : driver && (controls.driver.value || source || !selectedTree && !controls.model.value) ? driverAgent(driver) : undefined;
    markModel(trigger, agent);
    profileModel.disabled = locked;
    if (draft.profile) {
      show(profileModel, draft.profile.ref.profile_id);
      profileModel.title = draft.profile.label;
      const fixed = draft.profile.automatic ? undefined : driverAgent(draft.profile.driver);
      markModel(profileModel, fixed);
      profileModel.setAttribute("aria-label", [fixed && agentNames[fixed], profileModel.textContent].filter(Boolean).join(" · "));
    }
    const role = draft.edits.role?.value || source?.role || (!selectedTree && "general");
    const activeTurn = root?.state === "running" && session.caughtUp && !session.loading;
    show(active, source ? [activeTurn ? t("当前生效", "Currently active") : t("上次核实", "Last verified"),
      source.driver, source.model, root?.effort && t("强度 ", "Effort ") + levelName(source.driver, root.effort), t("职责 ", "Role ") + source.role,
      source.permission_rules.restricted && permissionSummary(source.permission_rules)].filter(Boolean).join(" · ") : "");
    const automatic = draft.profile?.automatic && !draft.edits.model;
    show(planned, automatic ? [draft.profile!.label, automaticStarHint, draft.profile!.ref.revision].join("\n") : draft.profile && !draft.edits.model ? t(`恒星预检 · ${draft.profile.driver} · ${draft.profile.label}\n版本 ${draft.profile.ref.revision}`,
      `Star preflight · ${draft.profile.driver} · ${draft.profile.label}\nRevision ${draft.profile.ref.revision}`)
      : [prefix, agent ? agentNames[agent] : driver, model, origin, draft.effort && t("强度 ", "Effort ") + effortLabel, role && t("职责 ", "Role ") + role].filter(Boolean).join(" · "));
    trigger.classList.toggle("staged", !!staged || !!draft.effort);
    show(note, capable ? t("留空沿用当前绑定。填写 provider/model 后按实例查找后端。",
      "Leave blank to inherit. The instance prefix in provider/model identifies the driver.")
      : t("本次连接不支持轮次选择，可清除已暂存的选择。", "This connection cannot change turn settings. You can clear your pending selection."));

    const result = draft.sent;
    last.hidden = !result || !!(root && result.run_id !== root.run_id && result.previous !== root.run_id);
    if (!last.hidden && result) {
      show(sentIds, t(`树 ID ${result.tree_id}\n轮次 ID ${result.run_id}`, `Tree ID ${result.tree_id}\nRun ID ${result.run_id}`));
      // The local receipt cannot override an archived or withheld message.
      if (result.input && hasInputHistory(connection)) result.input = "";
      show(sent, result.input);
    } else show(sent, "");
    show(limit, guiding ? "" : textProblem(input.value));
    const usable = draft.recovery?.current() && !draft.sending && !guiding && !locked;
    recovery.hidden = !usable;
    if (usable && recovery.firstChild !== draft.recovery!.node) recovery.replaceChildren(draft.recovery!.node);
    const rewind = localRewind();
    const unavailable = rewind && rewindProblem(session);
    const next = unavailable || nextRequest();
    const transfer = typeof next !== "string" && "prepare" in next ? next : undefined;
    const switching = transfer && !transfer.expected && !retry && !handoff.reviewing && automaticHandoff();
    const switchHint = (switching || transfer?.expected === "resume_unavailable" && !retry) && !root?.effort_locked
      && connection.status === "connected" && handoffHint(connection.negotiated, selectedContinuity(draft));
    const direct = switching && !draft.takeover;
    const review = transfer && !direct;
    if (root && draft.cancel && (root.run_id !== draft.cancel.run || root.state !== "running")) {
      delete draft.cancel;
    }
    const cancellation = draft.cancel;
    const cancelMessage = cancellation?.message && !root ? t(`轮次 ${cancellation.run} · ${cancellation.message}`,
      `Turn ${cancellation.run} · ${cancellation.message}`) : cancellation?.message;
    const drafting = root?.state === "running" && !waiting && !workflowTree && !deleting && session.caughtUp && !draft.sending;
    const sendHint = recheckEffort && typeof next !== "string" ? t("发送前将重新核实该模型的强度。", "This model’s effort will be checked before sending.")
      : staleEffort && typeof next !== "string" ? t("请重选强度或恢复默认。", "Reselect the effort or restore the default.")
      : typeof next === "string" ? (next === draft.error || drafting ? "" : next)
      : direct ? t("只交接筛选后的文字，不含附件。", "Only selected text is shared. Attachments are excluded.")
      : review ? t("先核对交接正文，确认后才会发送下一轮。", "Review the handoff text first. The next turn starts only after you confirm.")
      : driver === "antigravity" ? t("Antigravity CLI 仅支持文本，附加规则随输入发送。需现场批准的操作默认拒绝，已有官方策略仍生效。发送图片请使用支持图片的 ACP 会话。",
        "Antigravity CLI accepts text only. Additional rules accompany the input. Actions requiring live approval are denied by default. Existing official policies apply. Use an image-capable ACP session for images.")
      : video ? t("可只发视频或附问题。需 Native Gemini 开启 videoInput，恒星须允许视频。最多 8 MiB、60 秒，追问时会回放原视频。",
        "Send a video alone or with a question. Requires Native Gemini with videoInput and a star that allows video if selected. Up to 8 MiB and 60 seconds. Follow-ups replay the video.")
      : draft.attachment ? t(`已选 ${draft.attachment.length} 张。发送时按顺序上传。`, `${draft.attachment.length} selected. Uploaded in order on send. `) + limits.hint : limits.blocked;
    const routing = automatic && !draft.sending && !waiting && !workflowTree;
    show(hint, guiding ? "" : [switchHint, sendHint, routing && automaticStarHint].filter(Boolean).join(" "));
    const status = root?.handoff_state === "unconfirmed" || root?.handoff_state === "pending" ? handoff.details.textContent : "";
    const error = typeof draft.error === "string" ? { message: draft.error, failure: undefined } : draft.error;
    show(feedback, [error?.message, draft.cancelNotice?.message, cancelMessage, delivery?.notice || status].filter(Boolean).join("\n"));
    sendFailure.show(error?.failure ?? draft.readOnlyReason?.failure ?? delivery?.failure
      ?? (next === main?.message ? main?.failure : undefined));
    cancelFailure.show(draft.cancelNotice?.failure ?? cancellation?.failure);
    check.hidden = !waiting && !draft.cancelNotice;
    check.disabled = connection.status !== "connected" || session.loading || !!draft.cancelNotice?.checking || !!draft.unresolvedHandoff?.checking;
    if (!check.hidden) check.textContent = !waiting && draft.cancelNotice?.query ? t("核实取消回执", "Check cancellation receipt")
      : draft.unresolvedHandoff ? t("核实交接回执", "Check handoff receipt")
      : mustReopen() ? t("重新核实会话", "Recheck conversation")
      : waiting ? t("已核实，恢复发送", "Verified, resume sending") : t("已核实，关闭提示", "Verified, dismiss");
    const media = mediaStatus.hidden ? "" : mediaStatus.textContent;
    const warning = error?.message || draft.cancelNotice?.message || (cancellation && !cancellation.blocked && cancelMessage)
      || (mediaStatus.classList.contains("error") && media) || draft.readOnlyReason?.message
      || messages.querySelector(".failure-summary")?.textContent;
    const blocked = typeof next === "string" && !guiding && !drafting;
    const showSwitch = switchHint && delivery?.state === "recorded" && !delivery.historyFailed && root?.handoff_state === "applied";
    const headline = warning || (showSwitch && hint.textContent) || feedback.textContent || (blocked && hint.textContent) || media || hint.textContent || "";
    show(summary, headline);
    const deliveryLabel = awaiting ? handoffStatus[root!.handoff_state!] : t("投递待核实", "Check delivery");
    show(sendStatus, uncertain ? deliveryLabel
      : draft.sending ? t("发送中", "Sending") : !selectedTree && !last.hidden ? t("查看新会话回执", "View new chat receipt") : "");
    sendStatus.classList.toggle("warning", uncertain);
    check.classList.toggle("sc-busy", !!draft.cancelNotice?.checking || !!draft.unresolvedHandoff?.checking);
    expand.title = noticeLabel;
    expand.hidden = !headline;
    expand.classList.toggle("warning", !!warning || waiting || delivery?.state === "unknown" || !!delivery?.historyFailed);
    activity.hidden = check.hidden && recheck.hidden && compress.hidden;
    // The workflow console shares the exact cancellation receipt and unlock
    // action, without exposing the regular chat editor or its draft.
    if (workflowTree && (cancellation || draft.cancelNotice)) {
      const controls = document.getElementById("workflow-progress-controls")!;
      if (notices.parentElement !== controls) controls.prepend(notices);
    } else if (notices.parentElement !== panel) panel.prepend(notices);
    notices.hidden = sendStatus.hidden && expand.hidden && activity.hidden;
    if (expand.hidden && sendStatus.hidden && messages.matches(":popover-open")) messages.hidePopover();
    input.setAttribute("aria-label", guiding ? t("文字引导", "Text guidance") : workflowTree ? t("未发送的普通草稿，只读", "Unsent regular draft, read-only") : selectedTree ? t("下一轮草稿", "Next turn draft") : t("新对话草稿", "New conversation draft"));
    input.placeholder = guiding ? steering.queue ? t("排队补充下一轮要求", "Queue instructions for the next turn") : t("补充方向或要求", "Add instructions")
      : root?.state === "running" ? t("下一轮草稿", "Next turn draft")
      : draft.attachment ? t("添加说明（可选）", "Add a message (optional)") : t("描述任务", "Describe a task");
    const action = rewind ? t("回滚", "Rewind") : guiding ? steering.queue ? t("排到下一轮", "Queue for next turn") : t("立即引导", "Guide now")
      : uncertain || awaiting ? deliveryLabel : draft.sending ? t("发送中", "Sending")
      : typeof next === "string" ? prefix : turnAction(source, reference, !!transfer, !!direct);
    const changed = source && (source.model !== reference || source.driver !== driver);
    const currentBinding = source && (changed || awaiting || transfer || draft.effort) && [t("当前", "Current"), source.driver, source.model,
      root?.effort ? levelName(source.driver, root.effort) : t("继承", "Inherit")].join(" · ");
    const attempt = draft.attempt && draft.attempt.run === root?.run_id ? draft.attempt.request.prepare : undefined;
    const pending = attempt ?? delivery?.target;
    const proposed = awaiting ? pending && [pending.driver, pending.model, attempt?.effort && levelName(pending.driver, attempt.effort)].filter(Boolean).join(" · ")
      : automatic ? t("自动选模，目标与强度待定", "Automatic model and effort pending")
      : [driver, model, effortLabel || t("继承", "Inherit")].filter(Boolean).join(" · ");
    trigger.title = [currentBinding, [action, proposed].filter(Boolean).join(" · ")].filter(Boolean).join("\n");
    trigger.setAttribute("aria-label", [t("选择下一轮模型", "Choose the next model"), trigger.title].join(" · "));
    picker.option.title = trigger.title;
    picker.option.setAttribute("aria-label", [t("选择主模型与强度", "Choose model and effort"), trigger.title].join(" · "));
    const alert = changed || transfer || automatic || awaiting || waiting;
    show(recipient, alert && !guiding && !workflowTree && !rewind && !session.worktreeCleaned ? trigger.title : "");
    const sending = connection.status === "connected" && !uncertain && !deleting && (guiding ? steering.sending : !!draft.sending);
    send.title = sending ? t("发送中", "Sending") : `${action} (Enter)`;
    send.setAttribute("aria-label", send.title);
    send.setAttribute("aria-busy", String(sending));
    send.classList.toggle("sc-busy", sending);
    if (guiding) send.setAttribute("aria-describedby", "steer-hint");
    else if (direct || switchHint || draft.profile?.automatic) send.setAttribute("aria-describedby", hint.id);
    else send.removeAttribute("aria-describedby");
    send.disabled = rewind ? !!unavailable || !!draft.sending || waiting
      : guiding ? steering.disabled : attachments.checking || staleEffort && !recheckEffort || typeof next === "string" || !hasInput(next.input);
    renderStop();
    preview.hidden = rewind || guiding || (!direct && !retry);
    preview.disabled = send.disabled;
  }

  // The instance determines the driver. Keep one lookup while the user types
  // the model suffix, and never replace an explicitly selected driver.
  let bindingCheck: (() => boolean) | undefined;
  function inferBinding(previousRef?: string) {
    const owner = draft;
    const { edits } = owner;
    const ref = edits.model?.value ?? "";
    const slash = ref.indexOf("/");
    const prefix = slash > 0 ? ref.slice(0, slash) : "";
    if (previousRef?.startsWith(prefix + "/") && edits.provider?.value === prefix) return;
    if (edits.driver === owner.inferredDriver) delete edits.driver;
    if (!prefix) {
      delete edits.provider;
      return;
    }
    const provider = edits.provider = { value: prefix };
    const { connection, generation } = session;
    if (edits.driver || connection.status !== "connected" || !connection.negotiated.capabilities.includes("profiles")) return;
    const version = catalog;
    const current = (): boolean => bindingCheck === current && version === catalog && connection === session.connection
      && generation === session.generation && draft === owner && edits.provider === provider && !edits.driver
      && !session.deleteBlocked && !session.root?.archived_at && !session.workflowTree;
    bindingCheck = current;
    void readCatalog("running", current, undefined, true, connection.negotiated).catch(() => undefined).then(page => {
      if (bindingCheck !== current) return;
      const valid = current();
      bindingCheck = undefined;
      if (!valid) return;
      const instance = page?.items.find(item => item.provider_id === prefix && item.enabled !== false);
      if (!instance) return update();
      owner.inferredDriver = edits.driver = { value: instance.driver };
      edited();
    });
  }

  for (const name of names) {
    const control = controls[name];
    control.oninput = () => {
      if (control.disabled || session.workflowTree || session.deleteBlocked) return;
      if (name === "input" && steering.editing) return steering.edit(control.value);
      const previous = draft.edits[name]?.value;
      if (control.value) draft.edits[name] = { value: control.value };
      else delete draft.edits[name];
      if (name === "input") saveDraft();
      if (name === "driver" || name === "provider") bindingCheck = undefined;
      if (name === "model") {
        if (!control.value) delete draft.takeover;
        inferBinding(previous);
      }
      if (name === "driver" && !control.value && draft.edits.model) inferBinding();
      if (name === "driver" || name === "model" || name === "provider") {
        delete draft.effort;
        delete draft.picked;
      }
      edited();
    };
  }
  function clearTurnChoices() {
    bindingCheck = undefined;
    delete draft.preset;
    delete draft.presetProblem;
    delete draft.inferredDriver;
    delete draft.effort;
    delete draft.picked;
    delete draft.takeover;
    delete draft.profile;
    delete draft.subagent_model;
    for (const name of choices) delete draft.edits[name];
  }
  reset.onclick = () => {
    if (reset.disabled || isFrozen()) return;
    presets.cancel();
    clearTurnChoices();
    edited();
    settings.focus();
  };
  restore.onclick = () => {
    if (restore.hidden || restore.disabled || session.deleteBlocked || session.workflowTree) return;
    delete draft.effort;
    delete draft.picked;
    delete draft.takeover;
    delete draft.edits.driver;
    delete draft.edits.model;
    delete draft.edits.provider;
    refreshMain(true);
    edited();
    hideOptions();
    picker.trigger.focus();
  };
  function clearSubmitted(owner: ComposerDraft, submitted: Draft["edits"], effort: Draft["effort"]) {
    // Each edit has its own identity, including edits back to the same value.
    for (const name of Object.keys(submitted) as Field[]) {
      if (owner.edits[name] === submitted[name]) delete owner.edits[name];
    }
    if (owner.effort === effort) delete owner.effort;
    if (owner.picked?.edit === submitted.model) delete owner.picked;
    if (!owner.subagent_model) delete owner.preset;
    if (owner.edits.model === undefined) delete owner.takeover;
  }

  async function checkOriginalHandoff(owner: ComposerDraft, pending: NonNullable<ComposerDraft["unresolvedHandoff"]>) {
    const { connection, generation } = session;
    const { query, request, grants, previous } = pending;
    const { tree_id, workspace } = request.prepare;
    if (connection.status !== "connected") return;
    const ack = connection.negotiated;
    const current = () => draft === owner && owner.unresolvedHandoff === pending && session.connection === connection
      && session.generation === generation && session.selectedTree === tree_id && session.workspace === workspace
      && !session.deleteBlocked && !session.isRemoved(tree_id) && connection.negotiated === ack && JSON.stringify(ack) === grants;
    if (!current()) {
      owner.error = t("原交接的实例或权限已变化。请回到原连接核实，勿重发或改投。",
        "The original instance or permissions changed. Check the original connection. Do not resend or switch targets.") + " · " + query.request_id;
      update();
      return;
    }
    pending.checking = true;
    let review: HandoffRequest | undefined;
    update();
    try {
      const start = await checkHandoffStart(query, tree_id, ack);
      if (!start) return;
      // A view change can suppress settlement, but cannot undo a verified start.
      if (!("code" in start)) {
        if (previous === start.run_id || pending.run && pending.run !== start.run_id) return;
        pending.run ??= start.run_id;
      }
      if (!current()) return;
      if ("code" in start) {
        if (pending.run || start.code === "handoff_resume_unverified" && pending.action !== "resume") return;
        if (start.code === "handoff_resume_unverified" && request.context) {
          review = { ...request, context: { ...request.context, fresh: true }, expected: start.code };
        } else if (start.code === "handoff_context_overflow") review = request;
        owner.error = t("原交接请求已被拒绝，草稿已保留。", "The original handoff was refused. Your draft is safe.") + modelHint(start.code);
      } else {
        const head = session.root?.head_seq;
        const receipt = await get_turn_handoff({ params: start, ack, current });
        if (!current() || !receipt || !matchesAttempt(receipt, pending)) return;
        const root = session.root;
        if (receipt.reason === "handoff_not_sent" && (!session.caughtUp || root?.head_seq !== head)) return;
        const attempt = { ...pending, run: start.run_id };
        if (root && root.run_id === start.run_id && !observeReceipt(root, receipt, pending.hash, attempt)) return;
        if (receipt.state === "applied") {
          clearSubmitted(owner, pending.edits, pending.effort);
          owner.sent = { ...start, input: "", previous };
          delete owner.error;
          retry = undefined;
        } else {
          const reason = root && confirmedFailure(root, receipt, attempt);
          if (!root || !reason) return;
          delivery = { root, ack, instance: ack.instance_id, generation, hash: pending.hash, state: "unsent",
            notice: t("原交接未送达。请重新核对材料后再发送。", "The original handoff was not delivered. Review the material before sending again.") };
          delete owner.error;
          review = reason === "handoff_resume_unverified" && request.context
            ? { ...request, context: { ...request.context, fresh: true }, expected: reason } : request;
        }
        handoffHistory.get(session)?.received(start.run_id, receipt);
      }
      delete owner.unresolvedHandoff;
      delete owner.unresolvedAt;
      if (!session.root?.archived_at) saveDraft(true);
      const source = request.reviewed?.source.selection;
      if (review && source && session.root && sameSelection(session.root.selection, source)
        && (!("code" in start) || session.root.run_id === previous && session.root.head_seq === request.reviewed?.base_seq)
        && owner.edits.input === pending.edits.input && owner.effort === pending.effort
        && choices.every(key => owner.edits[key] === pending.edits[key])) pauseForReview(review);
      if (!("code" in start) && session.root?.run_id === previous) void session.openTree(tree_id);
    } catch {
      // A missing or malformed receipt never unlocks the original attempt.
    } finally {
      delete pending.checking;
      if (current()) owner.error = t("仍无法核实原交接。请稍后查原回执，勿重发或改投。",
        "Handoff still unverified. Check the original receipt later. Do not resend or switch targets.") + " · " + query.request_id;
      update();
    }
  }

  check.onclick = async () => {
    if (check.disabled || check.hidden) return;
    const activityPanel = document.getElementById("activity-panel");
    if (activityPanel?.matches(":popover-open")) activityPanel.hidePopover();
    const owner = draft;
    const notice = owner.cancelNotice;
    if (owner.unresolvedHandoff) return checkOriginalHandoff(owner, owner.unresolvedHandoff);
    if (owner.unresolvedAt === undefined && notice?.query) {
      const { connection } = session;
      notice.checking = true;
      update();
      const outcome = await checkRunReceipt(notice.query);
      delete notice.checking;
      if (connection === session.connection && owner.cancelNotice === notice && outcome) {
        delete notice.query;
        notice.checked = true;
        if (owner.cancel === notice.request) {
          notice.request.blocked = outcome === "accepted";
          notice.request.message = outcome === "accepted"
            ? t("已请求取消，等待 Core 返回终态。", "Cancellation requested. Waiting for the final status from Core.")
            : t("取消请求已被拒绝。", "Cancellation refused.") + " · " + outcome;
          delete owner.cancelNotice;
        } else {
          notice.message = t("原轮次取消回执", "Original cancellation receipt") + " · " + notice.request.run + " · "
            + (outcome === "accepted" ? t("已受理", "Accepted") : outcome);
        }
      }
      update();
      return;
    } else if (mustReopen()) {
      void session.openTree(session.selectedTree);
    } else if (draft.unresolvedAt !== undefined) {
      delete draft.unresolvedAt;
      delete draft.error;
      saveDraft(true);
      update();
    } else {
      delete draft.cancelNotice;
      update();
    }
    (session.workflowTree ? document.getElementById("runs-title")! : input).focus();
  };

  // A continuation uses Core's original binding. Check the catalog only
  // for an explicit effort or a newly selected target.
  function pickedTarget(owner: ComposerDraft) {
    if (!owner.picked || owner.picked.edit !== owner.edits.model) return false;
    const source = session.root?.selection;
    return !source || source.model !== owner.picked.edit.value || source.driver !== owner.edits.driver?.value
      || selectedContinuity(owner)?.resume.reason === "resume_unavailable";
  }

  async function verifyModel(owner: ComposerDraft, current: () => boolean, inherited?: TurnModel) {
    const { profile, edits } = owner;
    if (profile) {
      try {
        const { result, canSelect, profile: declaration } = await createProfileReader(session, current).preflight(profile.ref);
        if (!current()) return false;
        if (result.state === "allowed" && canSelect() && profile.effectiveMode === result.selection.effective_mode
          && (profile.automatic ? declaration.binding.slot === "default"
            : sameModel(profile, result.selection) && profile.permission === result.selection.effective_permission)) {
          return !edits.model && !owner.effort || verifyTarget(owner, current, inherited);
        }
        profile.invalid = true;
        owner.error = issue(t("恒星的模型或准入条件已变化，草稿已保留。请重新预检并选用恒星。",
          "The star's model or eligibility changed. Your draft is safe. Run preflight and select the star again.")
          + (result.state === "blocked" ? " " + (modelHint(result.reason) || result.reason) : ""), result);
      } catch (error) {
        if (!current()) return false;
        if (profileRejected((error as BridgeError)?.code)) profile.invalid = true;
        owner.error = issue(t("无法复核恒星，草稿已保留。", "Could not verify the star. Your draft is safe.") + profileProblem(error), error);
      }
      return false;
    }
    return verifyTarget(owner, current, inherited);
  }

  async function verifyTarget(owner: ComposerDraft, current: () => boolean, inherited?: TurnModel) {
    const { edits } = owner;
    const ref = edits.model?.value ?? owner.effort?.model;
    try {
      const checked = await catalogModel("running", current, ref, true, session.connection.status === "connected" ? session.connection.negotiated : undefined);
      if (!current()) return false;
      if (owner.effort && (!checked || !sameModel(owner.effort, checked)
          || !officialEffortDriver(checked.driver) && !checked.efforts?.includes(owner.effort.value))) {
        refreshModels();
        recover(owner, new EffortUnavailable(t("强度选项已变化，草稿已保留。请重新选择。", "Effort options changed. Your draft is safe. Choose an effort again.")));
        return false;
      }
      if (pickedTarget(owner) || owner.effort) {
        const { connection, root } = session;
        if (!checked?.item || owner.picked?.configured && !checked.item.configured
          || checked.driver !== (edits.driver?.value ?? owner.effort?.driver)
          || connection.status !== "connected" || admission(checked.item, root?.selection, owner, connection.negotiated,
            profiledTrees.has(session.selectedTree), owner.takeover).state === "blocked") {
          recover(owner, { code: "model_unavailable" }, t("模型目标或准入条件已变化，草稿已保留。请重新选择。",
            "Model or eligibility changed. Your draft is safe. Choose again."));
          return false;
        }
      }
      if (session.selectedTree) return true;
      if (!ref) {
        if (checked && inherited && sameModel(checked, inherited)) return true;
        recover(owner, { code: "model_unavailable" }, t("主模型已变化或所属实例已停用，草稿已保留。请核对新主模型后再发送。",
          "The main model changed or its instance is disabled. Your draft is safe. Check the model before sending."));
        refreshMain(true);
      } else {
        if (!checked && !pickedTarget(owner) && !owner.effort) return true;
        if (checked && checked.driver === (edits.driver?.value ?? owner.effort?.driver ?? "native")) return true;
        recover(owner, { code: "model_unavailable" }, checked ? t("模型与后端不符，请重新选择。", "Model and driver do not match. Choose again.") : t("新会话目录中没有此模型键。请先在设置中保存或重新选择。",
          "This model key is missing from the new conversation catalog. Save it in Settings or choose another model."));
      }
    } catch (error) {
      if (!current()) return false;
      // A manual selection is self-contained even without a readable catalog.
      if (ref && !owner.effort && !pickedTarget(owner) && (error as BridgeError)?.code !== "config_conflict") return true;
      owner.error = issue(t("无法核对新会话目录，草稿已保留。请刷新后重新发送。",
        "Could not check the new conversation catalog. Your draft is safe. Refresh and send again."), error);
      if (!ref) refreshMain(true);
    }
    return false;
  }

  function pauseForReview(request: HandoffRequest, initial?: PreparedTransfer, error?: unknown) {
    const { root, connection, generation } = session;
    const owner = draft;
    const { revision } = draft;
    if (connection.status !== "connected") return;
    const grants = JSON.stringify(connection.negotiated);
    const head = root?.head_seq, run = root?.run_id, agent = session.currentAgent;
    const source = root && structuredClone(root.selection);
    const replace = initial?.record.plan?.action === "replace";
    retry = { request, initial: replace ? undefined : initial, valid: () => session.root === root && session.generation === generation
      && root?.head_seq === head && root?.run_id === run && (!source || sameSelection(root!.selection, source))
      && (request.expected !== "resume_unavailable" || session.currentAgent === agent)
      && session.connection === connection && session.caughtUp && draft === owner && draft.revision === revision
      && JSON.stringify(connection.negotiated) === grants && draft.edits.input?.value === request.input
      && !session.deleteBlocked && !session.workflowTree && !session.root?.archived_at };
    if (!retry.valid()) return;
    if (replace) handoff.preview(request, owner, initial, true);
    if (!handoff.reviewing) owner.error = issue(t(`交接已暂停，本轮未发送。请点“${previewLabel}”核对交接内容。`,
      `Handoff paused. Nothing was sent. Choose “${previewLabel}” to review the handoff.`), error);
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
      || attempt.generation !== generation || attempt.catalog !== catalog || event?.type === "context.changed" || event?.type === "turn.rewound"
      || root && root.run_id !== attempt.run && root.run_id !== draft.sent?.previous)) delete draft.attempt;
    // The projection updates in place. An earlier acknowledgement cannot prove
    // the resumed Codex thread passed its end-of-turn history check.
    const finalCodex = root?.handoff_state === "applied" && root.selection.driver === "codex"
      && (root.state === "failed" || root.state === "cancelled");
    if (draft.unresolvedHandoff || !root?.handoff_state || profiledTrees.has(root.tree_id) && root.handoff_state !== "unconfirmed" && !finalCodex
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
    if (!unconfirmed && !finalCodex && saved && saved.action !== "replace") {
      if (root.handoff_state === "applied") delete draft.attempt;
      delivery = { root, ack, instance, generation, hash, notice: "", state: "recorded" };
      return;
    }
    if (!refresh && delivery?.ack === ack && delivery.instance === instance && delivery.generation === generation && delivery.hash === hash
      && delivery.root.tree_id === root.tree_id && delivery.root.run_id === root.run_id
      && delivery.root.handoff_state === root.handoff_state && (!finalCodex || delivery.finalCodex) && event?.type !== "handoff.compacted"
      && (unconfirmed ? delivery.root === root : delivery.state === "recorded" || delivery.root.state === root.state)) {
      recheck.hidden = delivery.state !== "unknown" && !(unconfirmed && delivery.state === "recorded") && !delivery.restore;
      recheck.disabled = !!delivery.restore && !emptyForRestore(draft);
      recheck.textContent = delivery.restore ? t("恢复原问题和选排", "Restore question and choices") : t("核实投递", "Check delivery");
      return;
    }
    if (draft.sending) {
      delivery = undefined;
      return;
    }
    const owner = draft;
    const state = delivery = { root, ack, instance, generation, hash, finalCodex, notice: "", state: "checking" } as NonNullable<typeof delivery>;
    const current = () => delivery === state && draft === owner && connection === session.connection && ack.instance_id === instance
      && generation === session.generation && workspace === session.workspace && !session.deleteBlocked && session.caughtUp && supportsShared(ack)
      && session.selectedTree === root.tree_id && session.root?.run_id === root.run_id && session.root.start_seq === root.start_seq
      && session.root.handoff_state === root.handoff_state && (!unconfirmed || session.root === root);
    const params = { tree_id: root.tree_id, run_id: root.run_id };
    void get_turn_handoff({ params, ack, current }).then(receipt => {
      if (!current()) return;
      if (!receipt || !observeReceipt(session.root!, receipt, hash, saved)) throw { code: "invalid_result" };
      handoffHistory.get(session)?.received(root.run_id, receipt);
      state.hash = receipt.confirmation_sha256;
      state.target = receipt.target;
      state.historyFailed = receipt.reason === "handoff_history_unverified";
      state.notice = state.historyFailed ? modelHint("handoff_history_unverified") : importStatus(receipt);
      if (!unconfirmed) {
        state.state = "recorded";
        if (receipt.state === "applied" && owner.attempt === saved) delete owner.attempt;
        return;
      }
      const original = saved && owner.attempt === saved && catalog === saved.catalog;
      const reason = confirmedFailure(root, receipt, original ? saved : undefined);
      if (!reason) {
        state.state = "recorded";
        state.notice = [state.notice, receipt.import?.result ? verifyHandoff : modelHint("handoff_delivery_unconfirmed")].filter(Boolean).join(" ");
        return;
      }
      state.state = "unsent";
      const hint = reason === "import_incomplete" ? t("导入未完成。", "Import incomplete.") : modelHint(reason);
      state.notice = [state.notice, hint, t("目标未收到本轮内容。", "The target did not receive this turn.")].filter(Boolean).join(" ");
      if (!original) return;
      delete owner.attempt;
      state.restore = () => {
        if (!current() || catalog !== saved.catalog || !emptyForRestore(owner)) return;
        delete state.restore;
        owner.edits = saved.edits;
        saveDraft(true);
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
    }).catch(error => {
      if (!current()) return;
      state.state = "unknown";
      const failure = failureOf(error);
      if (failure) state.failure = failure;
      state.notice = finalCodex ? t("Codex 已签收，暂时无法核实线程历史。请核实记录，勿重发原问题。", "Codex received the handoff. Recheck the thread history before continuing. Do not resend the original question.")
        : t("无法核实压缩结果，请重新核实交接记录。", "Could not verify compaction. Recheck the handoff record.")
        + (unconfirmed ? " " + modelHint("handoff_delivery_unconfirmed") : "");
    }).finally(() => { if (current()) update(); });
  }
  recheck.onclick = () => {
    if (delivery?.restore) return delivery.restore();
    if (delivery?.state !== "unknown" && !(delivery?.state === "recorded" && session.root?.handoff_state === "unconfirmed")) return;
    checkDelivery(undefined, true);
    update();
  };

  function recover(owner: ComposerDraft, error: unknown, explanation?: string) {
    const { connection, generation, selectedTree, root, workspace } = session;
    const { revision, profile } = owner;
    if (owner !== draft || owner.unresolvedAt !== undefined || connection.status !== "connected"
      || root?.handoff_state === "unconfirmed" && delivery?.state !== "unsent") return false;
    const code = (error as BridgeError)?.code;
    const ack = connection.negotiated;
    const version = catalog, view = viewGeneration;
    const source = root?.selection;
    const node = element("section", "", "recovery-actions");
    const current = () => draft === owner && owner.recovery?.node === node && owner.revision === revision
      && session.generation === generation && session.connection === connection && catalog === version
      && session.workspace === workspace && session.root?.selection === source && profile === owner.profile && viewGeneration === view
      && !steering.editing && (!selectedTree || session.caughtUp) && !session.loading
      && session.selectedTree === selectedTree && session.root?.run_id === root?.run_id
      && !session.deleteBlocked && !session.workflowTree && !session.worktreeCleaned
      && !session.root?.archived_at && owner.unresolvedAt === undefined
      && (session.root?.handoff_state !== "unconfirmed" || delivery?.state === "unsent");
    const levelFailure = error instanceof EffortUnavailable;
    const reason = explanation ?? (levelFailure ? error.message : modelHint(code));
    if (selectedTree && (code === "session_binding_missing" || code === "session_connection_changed" || code === "resume_unsupported")) {
      const choose = element("button", t("选择新模型接手历史", "Choose a model to take over history"), "quiet");
      choose.disabled = !root?.selection.backend_ref || !!owner.attachment;
      if (choose.disabled) node.append(element("span", owner.attachment
        ? t("交接只传文字，请先移除本次附件。", "Remove this turn’s attachments before a text handoff.")
        : t("缺少原绑定记录，无法安全交接。", "The original binding is missing. A safe handoff is unavailable.")));
      choose.onclick = () => {
        if (!current() || !canHandoff(root!.run_id)) return;
        owner.recovery!.takeover = true;
        chooseModel();
      };
      node.append(element("span", reason), choose);
    } else if (selectedTree && code === "modality_unsupported" && !owner.skip_history_media) {
      const skip = element("button", t("忽略旧附件并发送", "Skip previous attachments and send"), "quiet");
      skip.onclick = event => {
        if (event.detail > 1 || !current() || owner.sending) return;
        edited();
        owner.skip_history_media = true;
        update();
        sendDraft(false);
      };
      node.append(element("span", t("附件与当前模型不兼容。仅跳过历史附件，保留本次输入。",
        "The model cannot replay attachments. Skip old media and keep this input.")), skip);
    } else if (!selectedTree && code === "model_route_failed" && profile?.automatic) {
      const list = element("div", "", "line");
      node.append(element("span", t("自动选模失败，任务未启动。", "Automatic selection failed. The task did not start.")), list);
      owner.recovery = { node, current };
      recoveryModels(list, current, item => {
        const edits = { ...owner.edits, model: { value: item.model }, driver: { value: item.driver } };
        return admission(item, undefined, { ...owner, edits }, connection.negotiated, false).state === "allowed"
          && !owner.attachment?.some(media => attachmentProblem(session, { ...owner, edits }, media));
      }, item => {
        owner.inferredDriver = owner.edits.driver = { value: item.driver };
        owner.edits.model = { value: item.model };
        owner.edits.provider = { value: item.provider_id };
        owner.picked = { edit: owner.edits.model, configured: true };
        delete owner.effort;
        edited();
        sendDraft(false);
      });
    } else {
      const failure = failureOf(error);
      const credentials = code === "credential_unavailable" || code === "auth_required" || !!failure && credentialFailure(failure);
      if (!levelFailure && !credentials && !(failure && executableFailure(failure))
        && !["model_unavailable", "invalid_selection", "config_error", "permission_escalation", "official_permission_unavailable",
          "runtime_directory_error", "profile_candidates_exhausted", "unknown_provider", "unknown_model"].includes(code)) return false;
      if (profile && profileRejected(code)) profile.invalid = true;
      const { edits, effort } = owner;
      // Automatic preflight may show an example. It never identifies the failed provider.
      const binding = source ?? (profile?.automatic ? undefined : profile ?? main?.binding);
      const model = edits.model?.value ?? binding?.model;
      const driver = edits.driver?.value ?? source?.driver ?? (edits.model ? "native" : binding?.driver);
      const provider_id = model?.includes("/") && model.split("/", 1)[0];
      const note = element("span", reason || (credentials ? t("请核对登录状态与凭据。", "Check sign-in and credentials.")
        : t("请核对目标模型和连接设置。", "Check the model and connection settings.")));
      node.append(note);
      const ready = () => current() && !owner.sending;
      const locate = picker.links.locate;
      if (provider_id && driver && locate && supportsMethod(ack, "config_apply")) {
        const label = credentials ? t("定位凭据", "Locate credentials") : t("定位提供方", "Locate provider");
        const go = element("button", label + " · " + provider_id, "quiet");
        const valid = () => ready() && supportsMethod(ack, "config_apply");
        go.onclick = event => {
          if (event.detail <= 1 && valid()) locate({ current: valid, driver, provider_id, credentials, ...(failure && { failure }) });
        };
        node.append(go);
      }
      if (levelFailure && driver && model && (!effort || effort.model === model && effort.driver === driver)) {
        const official = officialEffortDriver(driver);
        const allowed = () => ack.capabilities.includes("core") && (official ? supportsMethod(ack, "config_get") : supportsMethod(ack, "config_catalog"))
          && (!effort?.source || effort.source.ack === ack && canDiscover(ack));
        if (allowed()) {
          const verify = element("button", t("重新核实强度", "Recheck effort"), "quiet");
          verify.onclick = async event => {
            const valid = () => ready() && allowed() && owner.effort === effort;
            if (!event.isTrusted || event.detail > 1 || verify.disabled || !valid()) return;
            verify.disabled = true;
            const frozen = !edits.model && (profile || root?.effort_locked);
            const level = effort?.value ?? (frozen ? profile?.effort ?? root?.effort : undefined);
            const item = !official && await catalogModel("running", valid, model).catch(() => undefined);
            const verified = official ? await verifyOfficialEffort({ ack, current: valid },
              { driver, model, effort: level, source: effort?.source, profile: !!frozen })
              : item && item.driver === driver && level && item.efforts?.includes(level);
            if (!valid()) return;
            verify.disabled = false;
            if (verified && item) rememberOptions(driver, model, item.efforts);
            note.textContent = verified ? t("强度已核实。草稿未发送。", "Effort verified. Your draft was not sent.")
              : t("仍无法核实，请核对目标或重选强度。", "Still unverified. Check the target or reselect effort.");
            if (verified) delete owner.error;
            update();
          };
          node.append(verify);
        }
      }
      if (ack.capabilities.includes("core")) {
        const choose = element("button", t("重新选择模型", "Choose another model"), "quiet");
        choose.onclick = event => { if (event.detail <= 1 && ready() && ack.capabilities.includes("core")) chooseModel(); };
        node.append(choose);
      }
    }
    owner.recovery = { node, current };
    owner.error = issue(explanation ?? (levelFailure ? error.message : writeError(error).message), error);
    return true;
  }

  async function submit(params: StartTurnParams, transfer?: HandoffRequest) {
    const { generation, connection, root, selectedTree } = session;
    if (attachments.checking || session.workflowTree || session.deleteBlocked || !!root?.archived_at || draft.sending || draft.unresolvedAt !== undefined || connection.status !== "connected"
      || root?.handoff_state === "unconfirmed" && delivery?.state !== "unsent") return;
    const owner = draft;
    const { profile, attachment, revision, effort: submittedEffort } = owner;
    const view = viewGeneration;
    const version = catalog;
    const picked = owner.picked;
    let paused: HandoffRequest | undefined;
    let pausedError: unknown;
    let initial: PreparedTransfer | undefined;
    if (params.effort !== submittedEffort?.value) return;
    const submitted = { ...owner.edits };
    const inherited = !profile && !submitted.model && !selectedTree ? main?.binding : undefined;
    if (profile?.ref !== params.profile_ref || (attachment && (params.handoff || transfer))) return;
    const ack = connection.negotiated;
    const instance = ack.instance_id;
    const grants = JSON.stringify(ack);
    const head = root?.head_seq, run = root?.run_id, agent = session.currentAgent;
    const source = root && structuredClone(root.selection);
    if ((submittedEffort || pickedTarget(owner)) && !ack.capabilities.includes("profiles")) return;
    let ticketed = false;
    let query: GetCommandReceiptParams | undefined;
    let acknowledged: string | undefined;
    const sameConnection = () => session.connection === connection && connection.negotiated === ack && JSON.stringify(ack) === grants;
    const sameBinding = () => session.root === root && (!source || sameSelection(root!.selection, source));
    const current = () => version === catalog && sameConnection() && sameBinding() && root?.head_seq === head && root?.run_id === run
      && (transfer?.expected !== "resume_unavailable" || session.currentAgent === agent)
      && (!(attachment || transfer || params.handoff) || view === viewGeneration && inAgentPanel() && !steering.editing)
      && generation === session.generation && params.workspace === session.workspace
      && session.selectedTree === selectedTree && !session.workflowTree
      && !session.worktreeCleaned && !session.deleteBlocked && !session.loading && (!selectedTree || (session.caughtUp
        && root?.tree_id === selectedTree && root.state !== "running" && !root.archived_at && !session.isRemoved(selectedTree)))
      && draft === owner && owner.revision === revision && owner.attachment === attachment && owner.effort === submittedEffort
      && owner.profile === profile && (!profile || currentProfile(session, profile) && !draftOriginProblem(session, owner))
      && (!inherited || main?.binding === inherited)
      && owner.edits.input === submitted.input && choices.every(key => owner.edits[key] === submitted[key]);
    if (document.activeElement === send) input.focus();
    const focus = document.activeElement === input ? focusGeneration : undefined;
    owner.sending = true;
    delete owner.recovery;
    owner.preparingHandoff = !!transfer && !params.handoff;
    delete owner.error;
    update();
    try {
      const preset = owner.preset;
      if (preset) {
        const problem = await checkPresetExtras(ack, {
          ...(preset.role && preset.role === submitted.role?.value && { role: preset.role }),
          ...(preset.child && preset.child.model === params.subagent_model && { child: preset.child }),
        }, current);
        if (!current()) return;
        if (problem) {
          owner.error = problem;
          return;
        }
      }
      if (transfer && !params.handoff) {
        if (!root || !current() || !automaticHandoff()) return;
        try {
          const prepared = await prepareTransfer(transfer, root, { ack, current }, undefined, submittedEffort?.source);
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
          if (!recover(owner, error)) owner.error = issue(t("交接准备失败，本轮未发送。", "Could not prepare the handoff. Nothing was sent. ") + message, error);
          return;
        }
      }
      ticketed = true;
      if (attachment) {
        const scope = selectedTree ? { workspace: params.workspace, tree_id: selectedTree } : { workspace: params.workspace };
        if (!await verifyImageLimits(owner, ack, current)) return;
        let key = Array.from(session.projects?.items.values() ?? []).find(project => project.workspace === params.workspace)?.workspace_key;
        const ids = new Set<string>();
        for (const [index, item] of attachment.entries()) {
          if (!current()) return;
          const position = (index + 1) + "/" + attachment.length;
          owner.uploadProgress = videoMime(item.file.type) ? t("正在核对视频…", "Checking video…")
            : (item.staged ? t("核对图片 ", "Checking image ") : t("上传图片 ", "Uploading image ")) + position + "…";
          update();
          try {
            const media_id = await stageMedia(item, scope, { ack, current }, update, key);
            if (!current()) return;
            key ??= item.staged!.key;
            if (ids.has(media_id)) {
              item.invalid = t("附件回执重复，请移除此项并重选。", "Duplicate attachment receipt. Remove this file and select it again.");
              return;
            }
            ids.add(media_id);
          } catch (error) {
            if (!current()) return;
            const failure = error as BridgeError;
            const hint = mediaFailure(item, failure);
            owner.error = issue([position, item.file.name, item.invalid || t("附件未就绪，本轮未投递。", "Attachment not ready. Nothing was sent."),
              hint, failure.code, failure.request_id].filter(Boolean).join(" · "), error);
            return;
          }
        }
        delete owner.uploadProgress;
        params.attachments = Array.from(ids, media_id => ({ media_id }));
      }
      // Use only the intended recipient. An automatic star's preflight
      // example and every other candidate are outside this foreground action.
      const target = root?.selection ?? (profile?.automatic ? undefined : profile);
      const driver = params.driver ?? target?.driver;
      const model = params.model ?? target?.model;
      if (officialEffortDriver(driver) && model) {
        owner.checkingModel = true;
        update();
        const frozen = !params.model && (profile || root?.effort_locked);
        const level = submittedEffort?.value ?? (frozen ? profile?.effort ?? root?.effort : undefined);
        const valid = await verifyOfficialEffort({ ack, current }, { driver, model, effort: level, source: submittedEffort?.source, profile: !!frozen });
        if (!current()) return;
        if (!valid) {
          recover(owner, new EffortUnavailable(t("未能核实目标模型的推理强度，本轮未发送。草稿已保留，请核对模型或重新选择强度。",
            "Could not verify the target model’s effort. Nothing was sent. Check the model or reselect the effort in your draft.")));
          return;
        }
        owner.checkingModel = false;
      }
      // Check after any upload, immediately before submitting the reviewed draft.
      if (submittedEffort || pickedTarget(owner) || !selectedTree && (profile || ack.capabilities.includes("profiles"))) {
        if (!current()) return;
        owner.checkingModel = true;
        update();
        if (!await verifyModel(owner, current, inherited) || !current()) return;
        owner.checkingModel = false;
        update();
      }
      if (attachment && !await verifyImageLimits(owner, ack, current)) return;
      // An app close can lose the receipt. Never offer an in-flight message
      // as an unsent draft on restart. Restore it only on a definite refusal.
      if (submitted.input && ack.mode === "persistent" && current()) {
        owner.submittingInput = submitted.input;
        draftStore.save(ack.mode, params.workspace, selectedTree, "");
      }
      const result = await start_turn({ params, ack, current, remember: key => { query = key; },
        rememberHandoffRun: id => { acknowledged = id; } });
      if (params.handoff && !sameConnection()) {
        acknowledged = result.run_id;
        throw { code: "run_unresolved", request_id: query?.request_id };
      }
      if (connection === session.connection) session.notifications?.started("agent", params.workspace, result.tree_id, root?.head_seq);
      if (params.handoff && transfer?.reviewed && generation === session.generation && version === catalog
        && connection === session.connection && ack.instance_id === instance && owner === draft && !session.isRemoved(result.tree_id)) {
        const action = params.handoff.action ?? "open";
        owner.attempt = { request: transfer, run: result.run_id, hash: params.handoff.confirmation_sha256, action,
          ack, instance, generation, catalog: version, revision, edits: submitted, picked, effort: submittedEffort };
        handoffHistory.get(session)?.submitted(result.run_id, params.handoff.confirmation_sha256, action);
      }
      if (owner === draft) retry = undefined;
      if (owner.revision === revision) delete owner.skip_history_media;
      delete owner.roleRegistration;
      clearSubmitted(owner, submitted, submittedEffort);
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
      const group = draftsFor(ack.mode, result.tree_id);
      const workspaceKey = workspacePathKey(params.workspace);
      if (sameInstance && inAgentPanel() && generation === session.generation && draft === owner && (!attachment || view === viewGeneration)
        && (!ticketed || connection === session.connection)) {
        draftsFor(ack.mode, "").delete(workspaceKey);
        if (owner.edits.input) {
          // Edits made after submission follow the new conversation.
          draftStore.save(ack.mode, params.workspace, "", "");
          draftStore.save(ack.mode, params.workspace, result.tree_id, owner.edits.input.value, true);
        }
        owner.sent = sent;
        group.set(workspaceKey, owner);
        void session.openTree(result.tree_id);
      } else {
        // Without a session list the original new-chat draft is the only way
        // to find this tree. Keep just its IDs here, never a second input copy.
        owner.sent = { ...result, input: "", previous: "" };
        const created: ComposerDraft = group.get(workspaceKey) ?? { edits: {},
          ...(params.system_prompt && { system_prompt: params.system_prompt }),
          ...(params.subagent_model && { subagent_model: params.subagent_model }) };
        if (owner.system_prompt === params.system_prompt) delete owner.system_prompt;
        if (owner.subagent_model === params.subagent_model) delete owner.subagent_model;
        created.sent ??= sent;
        group.set(workspaceKey, created);
      }
      if (sameInstance) {
        if (params.workspace === session.workspace) session.refreshRoots();
        else void session.loadProjects();
      }
    } catch (error) {
      const refusal = (error as BridgeError | null)?.code;
      const review = root && refusal && ticketed && (error as BridgeError).request_id && supportsShared(ack)
        ? afterRefusal(refusal, root, params, transfer, ack, agent) : undefined;
      const uncertain = !refusal || uncertainWrites.has(refusal) || refusal === "protocol_error" || refusal === "handoff_delivery_unconfirmed"
        || refusal === "resume_unavailable" && (!review || !sameConnection() || !sameBinding()
          || session.currentAgent !== agent || !automaticHandoff())
        || !!params.handoff && (["request_id_conflict", "instance_changed", "not_found"].includes(refusal)
          || refusal === "handoff_resume_unverified" && params.handoff.action !== "resume"
          || !!query && refusal !== "write_not_submitted" && !sameConnection());
      if (uncertain && params.handoff && transfer && query && run) {
        owner.unresolvedHandoff = { query, grants, previous: run, edits: submitted, effort: submittedEffort, request: transfer, ...(acknowledged && { run: acknowledged }),
          hash: params.handoff.confirmation_sha256, action: params.handoff.action ?? "open" };
      }
      if (!uncertain && (refusal === "write_not_submitted" || (error as BridgeError).request_id)
        && ack.mode === "persistent" && owner.unresolvedAt === undefined
        && owner.submittingInput && owner.edits.input === owner.submittingInput) {
        draftStore.save(ack.mode, params.workspace, selectedTree, owner.submittingInput.value, true);
      }
      if (!uncertain && refusal === "worktree_cleaned") {
        owner.readOnlyReason = { message: cleanedWorktreeHint, failure: failureOf(error) };
        if (params.workspace === session.workspace && session.connection === connection) session.markWorktreeCleaned();
        return;
      }
      if (!uncertain && root && review && current()) {
        if (refusal === "resume_unavailable" && (view !== viewGeneration || !inAgentPanel() || steering.editing)) return;
        paused = review;
        pausedError = error;
        if (refusal === "resume_unavailable") {
          const valid = () => current() && session.currentAgent === agent && automaticHandoff()
            && view === viewGeneration && inAgentPanel() && !steering.editing;
          try {
            owner.preparingHandoff = true;
            update();
            initial = await prepareTransfer(paused, root, { ack, current: valid }, undefined, submittedEffort?.source);
            if (!valid()) paused = undefined;
          } catch (cause) {
            paused = undefined;
            if (valid()) owner.error = issue(modelHint(refusal) + t(" 请重新核实会话和权限。", " Check the conversation and permissions again."), cause);
          }
        }
        if (refusal === "handoff_context_overflow") owner.error = issue(modelHint(refusal), error);
        return;
      }
      if (!uncertain && current() && refusal && recover(owner, error)) return;
      if (ticketed) {
        const failure = error as BridgeError;
        const { code, request_id } = failure;
        const action = attachment ? t("附件发送", "Attachment submission")
          : profile ? t("恒星首发", "First turn with a star")
          : params.handoff ? t("交接发送", "Handoff submission") : selectedTree ? t("续轮", "Next turn") : t("发送", "Send");
        const info = [code, request_id].filter(Boolean).join(" · ");
        if (code === "handoff_delivery_unconfirmed") {
          owner.unresolvedAt = generation;
          owner.error = issue(modelHint(code) + "\n" + info, error);
        } else if (uncertain) {
          owner.unresolvedAt = generation;
          owner.error = issue(action + t("结果未知，请先在原项目或其他端核实，切勿重复发送。\n",
            " · Result unknown. Check the original project or another client first. Do not send again.\n") + info, error);
        } else if (code === "write_not_submitted") {
          owner.error = params.handoff
            ? t(`本轮未投递，请核对连接、草稿和选择。交接正文上限 ${maxHandoffBytes >> 20} MiB，新请求上限 ${maxInputBytes >> 20} MiB。`,
              `Nothing was sent. Check your connection, draft and selection. Allow up to ${maxHandoffBytes >> 20} MiB for the handoff and ${maxInputBytes >> 20} MiB for the new request.`)
            : t("本轮未投递，请核对连接、草稿和选择。正文按 UTF-8 计算，最多 1 MiB。",
              "Nothing was sent. Check the connection, draft and selection. The message body can be up to 1 MiB in UTF-8.");
        } else {
          if (profile && (code === "instance_changed" || profileRejected(code))) profile.invalid = true;
          if (profile && !attachment) {
            owner.error = issue(t("恒星首发被拒绝。", "First turn with a star was rejected.") + profileProblem(error), error);
            return;
          }
          const hint = attachment ? mediaFailure(attachment[0], failure, attachment.length > 1) : code === "modality_unsupported"
            ? t("请核对模型、已绑定恒星和需要回放的历史附件。", "Check the model, bound star and any attachments that must be replayed.") : "";
          owner.error = issue([action + t("被拒绝。", " was rejected."), modelHint(code), hint || attachment?.[0].invalid, info].filter(Boolean).join(" "), error);
        }
        return;
      }
      const { message, unknown } = writeError(error);
      owner.error = issue(unknown ? t(`发送结果未知，请在最近会话或其他端核实，切勿重复发送。\n${message}`,
        `Send result unknown. Check recent conversations or another client. Do not send again.\n${message}`) : message, error);
      if (unknown) owner.unresolvedAt = session.generation;
    } finally {
      delete owner.submittingInput;
      delete owner.uploadProgress;
      owner.preparingHandoff = false;
      owner.checkingModel = false;
      owner.sending = false;
      update();
      if (paused && current()) {
        // Do not reopen over a different view or after focus left and came back.
        const foreground = initial && focus === focusGeneration && view === viewGeneration && inAgentPanel()
          && document.activeElement === input && !document.hidden && document.hasFocus() && !composing()
          && !panel.hidden && !steering.editing && !settingsPanel.open && !isFrozen() && !document.querySelector("dialog:modal, :popover-open");
        pauseForReview(paused, foreground ? initial : undefined, pausedError);
      }
    }
  }

  function localRewind() {
    return !steering.editing && session.root?.state !== "running" && /^\/rewind(?:\s|$)/i.test(input.value.trim());
  }

  function sendDraft(previewOnly: boolean) {
    if (send.disabled || send.hidden) return;
    if (localRewind()) {
      if (!previewOnly && !rewindProblem(session)) {
        openRewind(session);
        input.value = "";
        input.dispatchEvent(new Event("input"));
      }
      return;
    }
    if (steering.editing) {
      if (!previewOnly) steering.send();
      return;
    }
    const next = nextRequest();
    if (typeof next === "string" || !hasInput(next.input)) return;
    if ("prepare" in next) {
      if (document.querySelector("dialog:modal")) {
        draft.error = t("请关闭当前面板，核对草稿后再准备交接。", "Close the current panel and check your draft before preparing a handoff.");
        update();
        return;
      }
      if (previewOnly || draft.takeover || retry || next.expected || handoff.reviewing || !automaticHandoff()) handoff.preview(next, draft, retry?.initial);
      else void submit(transferTarget(next), next);
    } else if (!previewOnly) void submit(next);
  }
  const composing = submitOnEnter(input, () => sendDraft(false));
  // Focus moves on pointer down. Keep the pressed control in place until the
  // click lands, including when leaving an empty draft for a question or Stop.
  let pressing = false;
  function updateGuidanceLayout() {
    const empty = steering.editing && !input.value && !draft.edits.input && !draft.attachment && !composing();
    if (empty && pressing) return;
    editor.classList.toggle("idle-guidance", empty && document.activeElement !== input);
  }
  input.onfocus = updateGuidanceLayout;
  input.onblur = () => { focusGeneration++; updateGuidanceLayout(); };
  window.addEventListener("blur", () => { focusGeneration++; });
  document.addEventListener("visibilitychange", () => { focusGeneration++; });
  editor.addEventListener("compositionstart", updateGuidanceLayout);
  editor.addEventListener("compositionend", updateGuidanceLayout);
  window.addEventListener("pointerdown", event => {
    pressing = event.button === 0 && (event.target === input || document.activeElement === input);
  }, true);
  function releasePress() {
    if (!pressing) return;
    pressing = false;
    const { generation } = session, owner = draft, view = viewGeneration;
    requestAnimationFrame(() => {
      if (owner === draft && generation === session.generation && view === viewGeneration && !panel.hidden) updateGuidanceLayout();
    });
  }
  window.addEventListener("pointerup", releasePress, true);
  window.addEventListener("pointercancel", releasePress, true);
  window.addEventListener("blur", releasePress);
  send.onclick = event => {
    if (!composing() && event.detail <= 1) sendDraft(false);
  };
  preview.onclick = () => {
    if (!preview.hidden && !preview.disabled) sendDraft(true);
  };
  panel.onkeydown = (event) => {
    if (event.isComposing || event.keyCode === 229) return;
    if (event.repeat && event.key === "Enter" && event.target instanceof HTMLButtonElement) event.preventDefault();
    if (event.key !== "Escape" || event.defaultPrevented || (event.target as Element).closest("dialog")) return;
    if ((event.target as Element).closest(":popover-open") === settings) {
      event.preventDefault();
      agentOptions.dismiss();
    } else if (last.open && last.contains(event.target as Node)) {
      event.preventDefault();
      last.open = false;
      receipt.focus();
    }
  };

  function describeCancel() {
    const count = session.root!.tree_state.filter(node =>
      node.parent_task_id && ["admitted", "queued", "running", "waiting"].includes(node.state)).length;
    show(confirm, count ? t(`取消整轮及 ${count} 个活动子任务`, `Cancel turn and ${count} active subtask${count === 1 ? "" : "s"}`)
      : t("取消整轮", "Cancel entire turn"));
  }
  function closeCancel() {
    const focused = card.contains(document.activeElement);
    target = undefined;
    card.hidden = true;
    renderStop();
    const stop = session.workflowTree ? workflowCancel : cancel;
    if (focused) (stop.hidden || stop.disabled ? document.getElementById("activity-trigger")! : stop).focus({ preventScroll: true });
  }
  let openedAt = 0;
  cancel.onclick = workflowCancel.onclick = event => {
    const { connection, generation, root } = session;
    const stop = session.workflowTree ? workflowCancel : cancel;
    if (event.detail > 1 || event.currentTarget !== stop || stop.hidden || target || connection.status !== "connected" || !root || !canCancel()) return;
    const { tree_id, run_id } = root;
    openedAt = event.timeStamp;
    target = { tree_id, run_id, generation, connection, workspace: session.workspace, instance: connection.negotiated.instance_id };
    confirm.setAttribute("aria-description", t(`树 ID ${tree_id} · 轮次 ID ${run_id}`, `Tree ID ${tree_id} · Run ID ${run_id}`));
    describeCancel();
    renderStop();
    card.hidden = false;
    keep.focus({ preventScroll: true });
  };
  keep.onclick = closeCancel;
  window.addEventListener("keydown", event => {
    if (!target || event.key !== "Escape" || event.defaultPrevented || event.repeat || event.isComposing || event.keyCode === 229
      || document.querySelector("dialog:modal, :popover-open")) return;
    event.preventDefault();
    closeCancel();
  });
  confirm.onclick = async event => {
    // The second press can land on a different button and reset detail to 1.
    if (event.detail > 1 || event.detail === 1 && event.timeStamp - openedAt < 300 || !target || !confirmedTarget()) return;
    const { tree_id, run_id, generation, connection, workspace, instance } = target;
    if (connection.status !== "connected") return;
    closeCancel();
    (session.workflowTree ? document.getElementById("activity-trigger")! : input).focus({ preventScroll: true });
    const request: NonNullable<Draft["cancel"]> = { run: run_id, message: t("正在请求取消…", "Requesting cancellation…"), blocked: true };
    const owner = draft;
    owner.cancel = request;
    update();
    // Drain the visible tail without putting rendering on the IPC path.
    queueMicrotask(() => {
      if (generation === session.generation && session.root?.run_id === run_id) drainOutput?.();
    });
    try {
      await cancel_run({
        params: { tree_id, run_id }, ack: connection.negotiated,
        current: () => session.connection === connection && connection.negotiated.instance_id === instance
          && session.generation === generation && session.workspace === workspace && session.selectedTree === tree_id
          && session.caughtUp && !session.deleteBlocked && session.root?.run_id === run_id && session.root.tree_id === tree_id
          && session.root.state === "running" && !session.root.cancelRequests?.has(tree_id)
          && owner === draft && owner.cancel === request,
      });
      request.message = t("已请求取消，等待 Core 返回终态。", "Cancellation requested. Waiting for the final status from Core.");
    } catch (error) {
      const { message, unknown } = writeError(error);
      request.blocked = unknown;
      request.message = unknown ? "" : message;
      const failure = failureOf(error);
      if (failure) request.failure = failure;
      if (unknown && (!owner.cancel || owner.cancel === request)) {
        const { request_id } = error as BridgeError;
        owner.cancelNotice = { failure, request,
          ...(request_id && { query: { method: "cancel_run", origin_instance: instance, request_id } }),
          message: t(`取消结果未知，请核实树 ${tree_id} 的轮次 ${run_id}，切勿重复取消。\n${message}`,
            `Cancellation result unknown. Check turn ${run_id} in tree ${tree_id}. Do not cancel again.\n${message}`) };
      }
    }
    update();
  };
  function leaveView() {
    presets.cancel();
    stopDiscovery();
    hideOptions();
    viewGeneration++;
    if (handoff.reviewing) handoff.invalidate();
    if (retry) retry.initial = undefined;
    if (target) closeCancel();
    if (messages.matches(":popover-open")) messages.hidePopover();
    leaveEditor();
    attachments.cancel();
  }
  function insertQuote(quote: string): string {
    const { connection, selectedTree, workspace } = session;
    if (!workspace || panel.hidden || !inAgentPanel() || settingsPanel.open || isFrozen()
      || connection.status !== "connected" || connection !== draftConnection || session.loading
      || selectedTree && !session.caughtUp || drafts[draftMode].get(selectedTree)?.get(workspacePathKey(workspace)) !== draft
      || input.disabled || input.readOnly || composing() || mediaLocked() || localRewind()) {
      return t("请先回到可编辑的 Agent 正文草稿，再引用改动。", "Return to an editable Agent message draft to quote this change.");
    }
    const text = input.value && !input.value.endsWith("\n") ? input.value + "\n" + quote : input.value + quote;
    const problem = textProblem(text);
    if (problem) return problem;
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
    return "";
  }
  function canChooseModel() {
    return !picker.trigger.disabled && !picker.trigger.hidden && !models.hidden && !actions.hidden && !session.workflowTree;
  }
  function chooseModel() {
    if (!canChooseModel()) return;
    picker.trigger.focus({ preventScroll: true });
    if (!picker.menu.matches(":popover-open")) picker.trigger.click();
  }
  function canHandoff(run: string) {
    const { connection, root } = session;
    return root?.run_id === run && !root.archived_at && root.state !== "running" && session.caughtUp && !draft.attachment
      && root.handoff_state !== "unconfirmed" && !draft.sending && !!root.selection.backend_ref
      && connection.status === "connected" && connection.negotiated.capabilities.includes("core") && canChooseModel();
  }
  function archiveTree(tree: string) {
    // A late refusal must not restore text retired by an archive or deletion.
    for (const owner of drafts[draftMode].get(tree)?.values() ?? []) delete owner.submittingInput;
    if (draftMode === "persistent") draftStore.forgetTree(tree);
  }
  function forgetTree(tree: string) {
    archiveTree(tree);
    profiledTrees.delete(tree);
    drafts[draftMode].delete(tree);
    for (const blank of drafts[draftMode].get("")?.values() ?? []) {
      if (blank.sent?.tree_id === tree) delete blank.sent;
    }
  }
  function updateDrafts() {
    const blockers: UpdateBlocker[] = [];
    const bodies: { workspace: string; tree: string; text: string }[] = [];
    const where = (workspace: string, tree: string) => workspace + " · " + (tree || t("新对话", "New conversation"));
    for (const mode of Object.keys(drafts) as DraftMode[]) {
      for (const [tree, group] of drafts[mode]) for (const [workspace, owner] of group) {
        const location = where(workspace, tree);
        const block = (reason: string) => blockers.push({ location, reason,
          target: mode !== "persistent" ? { kind: "conversation", workspace, tree, mode }
            : session.isArchived(tree) ? { kind: "archive", workspace } : { kind: "conversation", workspace, tree } });
        const guidance = steering.updateBlocker(owner);
        if (guidance) block(guidance);
        if (owner === draft && presets.checking) block(t("正在核对常用组合，请稍候。", "Checking the saved preset. Please wait."));
        if (owner.attachment || owner === draft && attachments.checking) {
          block(t("附件仅在本窗口保留。请完成发送或移除附件。", "Attachments are kept in this window only. Finish sending or remove them."));
        }
        if (owner.roleRegistration?.value || owner.roleRegistration?.pending || owner.profile || owner.system_prompt || owner.subagent_model || owner.effort
          || choices.some(name => owner.edits[name])) {
          block(t("本轮的模型、角色或临时选项尚未使用。请在 Agent 选项中核对，按需清除本轮选择或临时提示词。",
            "Review the model, role or temporary options in Agent options. Clear this turn’s choices or the temporary prompt if needed."));
        }
        if (owner.handoffPending || owner === draft && retry?.valid()) {
          block(t("请核实交接回执并处理保留的问题，勿重复投递。", "Review the handoff receipt and any retained question. Do not resend."));
        }
        if (owner.cancelNotice && !owner.cancelNotice.checked || owner.unresolvedAt !== undefined || owner.sending) {
          block(t("请等待发送或取消回执，结果未知时回到原会话核实，勿重复提交。",
            "Wait for the send or cancellation receipt. Verify unknown outcomes in the original conversation without resubmitting."));
          // An in-flight or unconfirmed submission must never be restored as
          // an unsent message. The normal receipt path owns its storage key.
          continue;
        }
        const text = owner.edits.input?.value;
        if (!text) continue;
        if (mode !== "persistent" || session.isArchived(tree)) {
          block(t("此稿仅在本窗口保留。请回到原对话保留正文，归档会话需先恢复。",
            "This draft is only in this window. Keep a copy in the original chat. Restore archived chats first."));
        } else bodies.push({ workspace, tree, text });
      }
    }
    if (composing()) blockers.push({ location: where(session.workspace, session.selectedTree),
      target: { kind: "conversation", workspace: session.workspace, tree: session.selectedTree },
      reason: t("请先完成输入法组字。", "Finish composing text first.") });
    return { blockers, bodies, where };
  }
  function updateIdle() {
    const { blockers, bodies } = updateDrafts();
    return !blockers.length && !bodies.length;
  }
  function updateCheckpoint() {
    const { blockers, bodies, where } = updateDrafts();
    const missing = draftStore.checkpoint(bodies);
    const storage = t("无法核实本机正文草稿。请检查本机存储、保留副本或缩短正文（每份 64 KiB，最多 64 份）。",
      "Could not verify the local draft. Check storage, keep a copy or shorten the text (64 KiB each, up to 64 drafts).");
    if (!missing && !bodies.length) blockers.push({ location: t("对话草稿", "Conversation drafts"), reason: storage });
    for (const { workspace, tree } of missing ?? bodies) blockers.push({ location: where(workspace, tree), reason: storage,
      target: { kind: "conversation", workspace, tree } });
    return { generation: draftStore.generation + editGeneration, blockers };
  }
  return { update, updateIdle, updateCheckpoint, leaveView, insertQuote, canChooseModel, chooseModel, canHandoff, sharedContext: handoff.materials, lookupHandoff: handoff.lookup,
    set drainOutput(callback: () => void) { drainOutput = callback; },
    followOutput: () => handoff.update(false, profiledTrees.has(session.selectedTree)), watchProfile,
    modelLinks: picker.links, attachDefaults: agentOptions.attach, refreshModels, pinHistory: steering.pinHistory, archiveTree, forgetTree };
}
