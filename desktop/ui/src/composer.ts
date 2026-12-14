import { cancel_run, requiresTurnTicket, start_turn } from "./bridge";
import { supportsVideoInput, videoMime } from "./types";
import { createHandoff } from "./handoff";
import { hasInputHistory } from "./history";
import { createMediaPicker, mediaFailure, mediaProblem, stageMedia, uncertainWrites } from "./media-input";
import { catalogModel, sameModel, sources, type TurnModel } from "./model-candidates";
import { createModelPicker } from "./model-picker";
import { createProfilePicker } from "./profile-picker";
import { createProfileReader, profileProblem, profileRejected } from "./profiles";
import type { ThreadSession } from "./session";
import { antigravityProblem, choices, currentProfile, element, modelHint, nextTurn, writeError, type Draft, type Field } from "./turn";
import type { BridgeError, RunParams, StartTurnParams } from "./types";
import "./composer.css";

// A terminal event can precede a cancellation receipt. Keep its request ID
// available for verification even after the running controls disappear.
type ComposerDraft = Draft & { cancelNotice?: string; checkingModel?: boolean; inherited?: TurnModel; readOnlyReason?: string };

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
  menu.append(new Option("不指定", ""), ...values.map((value) => new Option(value, value)));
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
  panel.setAttribute("aria-label", "轮次控制");
  const last = element("details", "", "last");
  const receipt = element("summary", "最近一次发送回执");
  const sentIds = element("p", "", "hint");
  const sent = element("p", "", "sent");
  last.append(receipt, sentIds, sent);

  const models = element("div", "", "model-choice");
  const active = element("p", "", "hint");
  const planned = element("p");
  const restore = element("button", "撤销换模", "quiet restore-model");
  const manual = element("button", "", "quiet access");
  const permission = element("span");
  manual.append(icon("M12 2 4 5v6c0 5 4 9 8 11 4-2 8-6 8-11V5z M9 12l2 2 4-4"), permission);
  const settings = element("section", "", "turn-settings");
  settings.id = "turn-settings";
  settings.popover = "auto";
  settings.tabIndex = -1;
  settings.setAttribute("aria-label", "模式、恒星与完整绑定");
  manual.popoverTargetElement = settings;
  manual.setAttribute("aria-controls", settings.id);
  const note = element("p", "", "hint");
  const fields = element("div", "", "choices");
  const reset = element("button", "清除选择", "quiet");
  const labels = { driver: "后端", model: "完整模型引用", mode: "请求模式", provider: "实例 ID 校验", role: "根任务职责" };
  const input = element("textarea");
  input.id = "draft";
  input.rows = 2;
  input.autocomplete = "off";
  input.setAttribute("aria-keyshortcuts", "Control+Enter");
  const controls = {
    input, driver: select("native", "codex", "claude", "acp"), model: field("provider/model"),
    mode: select("agent", "plan"), provider: field("可选，核对模型前缀"), role: field("general / explore / 自定义"),
  };
  const antigravity = new Option("antigravity · Gemini", "antigravity");
  controls.driver.add(antigravity);
  controls.mode.setAttribute("aria-label", "下一轮请求模式");
  controls.mode.title = "下一轮请求模式";
  for (const key of choices) {
    const label = element("label", labels[key]);
    label.append(controls[key]);
    fields.append(label);
  }
  const caption = element("div", "", "line");
  const heading = element("h3", "模式与绑定");
  const done = element("button", "完成", "quiet");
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
  const picker = createModelPicker(session, () => draft, profiledTrees, input, (driver, model, provider) => {
    delete draft.effort;
    draft.edits.driver = { value: driver };
    draft.edits.model = { value: model };
    draft.edits.provider = { value: provider };
    edited();
  }, () => {
    showSettings(true);
    settings.focus();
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
      heading.textContent = "选用恒星前请先清除选择";
      reset.focus();
      return;
    }
    showSettings(false);
    roles.open();
  };
  const profileModel = element("button", "", "quiet profile-model");
  profileModel.popoverTargetElement = settings;
  const effort = element("select", "", "turn-effort");
  effort.setAttribute("aria-label", "本轮推理强度");
  models.append(picker.trigger, profileModel, effort);
  roleActions.append(roles.trigger, roles.clear, restore, reset);

  const editor = element("div", "", "editor");
  const status = element("div", "", "turn-status");
  const activity = element("div", "", "activity");
  const messages = element("div", "", "messages");
  const hint = element("p", "", "hint");
  const feedback = element("p", "", "feedback");
  const actions = element("div", "", "actions");
  const check = element("button");
  const cancel = element("button", "取消当前整轮", "cancel");
  const send = element("button", "", "primary send");
  send.append(icon("M12 20V4m-7 7 7-7 7 7"));
  hint.setAttribute("role", "status");
  feedback.setAttribute("role", "status");
  feedback.tabIndex = 0;
  const handoff = createHandoff(session, input, submit);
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
  activity.append(check, cancel);
  messages.append(feedback, hint);
  status.append(messages, activity);
  actions.append(attachments.pick, models, send, picker.menu);
  editor.append(attachments.row, input, actions);
  const card = element("section", "", "chat-card cancel-run");
  card.hidden = true;
  card.setAttribute("aria-label", "确认取消整轮");
  const identity = element("p");
  const keep = element("button", "继续运行");
  const confirm = element("button", "确认取消整轮", "cancel");
  const buttons = element("div", "", "line");
  buttons.append(keep, confirm);
  card.append(element("h3", "取消当前轮次及其所有活动子任务？"), identity, buttons);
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
  const names = Object.keys(controls) as Field[];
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
    main = { current, message: "正在读取主模型…" };
    void catalogModel("running", current).then(binding => {
      if (!current()) return;
      if (binding && draft.inherited && !sameModel(draft.inherited, binding) && !draft.edits.model && !draft.profile
          && hasInput(draft.edits.input?.value ?? "") && draft.unresolvedAt === undefined && (!draft.sending || draft.checkingModel)) {
        draft.error = "主模型已变化，草稿已保留。请核对新主模型后再发送。";
      }
      main = binding ? { current, binding, message: "" } : { current, message: "未找到主模型，请在设置中配置或选择模型。" };
      update();
    }, () => {
      if (!current()) return;
      main = { current, message: "主模型读取失败，请重新打开模型目录或手填后端和完整引用。" };
      update();
    });
  }
  let options: { current(): boolean; driver: string; model: string; levels?: string[] } | undefined;
  let renderedOptions = "";
  function updateEffort(driver: string | undefined, model: string, locked: boolean) {
    const { connection, generation, selectedTree, root } = session;
    const owner = draft;
    const caps = connection.status === "connected" && connection.negotiated.capabilities;
    const allowed = caps && caps.includes("turn_effort") && caps.includes("turn_selection") && caps.includes("config_catalog")
      && !locked && (!selectedTree || root?.effort_locked === false) && driver && model.includes("/")
      && (!draft.edits.provider || model.split("/", 1)[0] === draft.edits.provider.value);
    const binding = main?.binding;
    let levels: string[] | undefined;
    if (!allowed) options = undefined;
    else if (binding && binding.model === model && binding.driver === driver) {
      options = undefined;
      levels = binding.efforts;
    } else if (options?.current() && options.model === model && options.driver === driver) {
      levels = options.levels;
    } else {
      const current = (): boolean => options?.current === current && generation === session.generation
        && connection === session.connection && owner === draft;
      const request: NonNullable<typeof options> = { current, driver, model };
      options = request;
      void catalogModel("running", current, model).catch(() => undefined).then(item => {
        if (!current()) return;
        request.levels = item?.driver === driver ? item.efforts ?? [] : [];
        update();
      });
    }
    const selected = draft.effort;
    const stale = selected && (selected.driver !== driver || selected.model !== model || !levels?.includes(selected.value));
    const values = levels ?? [];
    effort.hidden = !values.length && !selected;
    effort.disabled = session.deleteBlocked || session.workflowTree || !!draft.profile;
    effort.classList.toggle("staged", !!selected);
    effort.title = (selectedTree ? "下一轮" : "本次") + "推理强度，仅本轮生效。";
    const key = JSON.stringify([values, stale ? selected.value : ""]);
    if (renderedOptions !== key) {
      renderedOptions = key;
      effort.replaceChildren(new Option("默认", ""), ...values.map(value => new Option(value, value)));
      if (stale) {
        const prior = new Option(selected.value + " · 待核实", "");
        prior.disabled = true;
        effort.add(prior);
      }
    }
    if (stale) effort.selectedIndex = effort.options.length - 1;
    else effort.value = selected?.value ?? "";
    effort.oninput = () => {
      if (draft !== owner || effort.disabled) return;
      if (effort.value && driver && values.includes(effort.value)) draft.effort = { driver, model, value: effort.value };
      else delete draft.effort;
      edited();
    };
    return stale;
  }

  function refreshModels() {
    options = undefined;
    if (picker.menu.matches(":popover-open")) picker.menu.hidePopover();
    refreshMain(true);
    update();
  }

  function edited() {
    // Clearing a previously empty field after editing is still a new draft.
    draft.revision = (draft.revision ?? 0) + 1;
    if (draft.unresolvedAt === undefined) delete draft.error;
    update();
  }

  function nextRequest() {
    if (session.deleteBlocked) return "正在确认删除结果，草稿和下一轮选择暂时只读。";
    if (draft.readOnlyReason) return draft.readOnlyReason;
    if (draft.checkingModel) return "正在核对模型…";
    const next = nextTurn(session, draft, session.root?.effort_locked ?? profiledTrees.has(session.selectedTree), main?.binding);
    if (typeof next !== "string" && !draft.profile && !draft.edits.model && main?.message) return main.message;
    if (typeof next === "string" || !draft.attachment || session.connection.status !== "connected") return next;
    return mediaProblem(draft.attachment, session.connection.negotiated) || next;
  }

  function hasInput(text: string) {
    return !!draft.attachment || /\P{White_Space}/u.test(text);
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

  function update() {
    const { workspace, selectedTree, root, connection, workflowTree } = session;
    handoff.update();
    picker.update();
    refreshMain();
    panel.hidden = !workspace || connection.status === "closed";
    if (panel.hidden) {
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
    for (const name of names) {
      const value = draft.edits[name]?.value ?? "";
      if (controls[name].value !== value) controls[name].value = value;
    }
    const selected = choices.filter((name) => draft.edits[name]);
    const profiled = root?.effort_locked ?? profiledTrees.has(selectedTree);
    const stagedRole = !!draft.profile;
    roles.update();
    if (workflowTree) showSettings(false);
    // A cold tree can be identified after a user has already typed a draft.
    // Keep that text copyable without offering a normal turn.
    editor.hidden = workflowTree && !draft.edits.input && !draft.attachment;
    actions.hidden = workflowTree;
    manual.hidden = workflowTree;
    picker.trigger.hidden = fields.hidden = reset.hidden = stagedRole;
    profileModel.hidden = !stagedRole;
    if (!selected.length || !settings.matches(":popover-open")) heading.textContent = stagedRole ? "恒星绑定" : "模式与绑定";
    const capable = connection.status !== "connected" || connection.negotiated.capabilities.includes("turn_selection");
    antigravity.disabled = connection.status !== "connected" || !!antigravityProblem(connection.negotiated);
    // Keep the confirmed draft copyable, but do not accept edits a late
    // delete receipt would discard. The lock follows this tree across views.
    const deleting = session.deleteBlocked;
    if (deleting && draft.sending) draft.revision = (draft.revision ?? 0) + 1;
    const video = draft.attachment && videoMime(draft.attachment.file.type);
    const canVideo = connection.status === "connected" && supportsVideoInput(connection.negotiated);
    attachments.render(draft.attachment, connection.status === "connected" && connection.negotiated.capabilities.includes("media_attachments"),
      deleting || workflowTree, canVideo ? "both" : "image");
    input.readOnly = deleting || workflowTree;
    manual.disabled = deleting || workflowTree;
    picker.trigger.disabled = manual.disabled || stagedRole;
    if ((deleting || workflowTree) && picker.menu.matches(":popover-open")) picker.menu.hidePopover();
    for (const name of choices) controls[name].disabled = deleting || stagedRole || workflowTree || !capable
      || (profiled && (name === "mode" || name === "role"));
    reset.disabled = deleting || stagedRole || workflowTree || (!selected.length && !draft.effort);
    const staged = controls.model.value || controls.driver.value || controls.provider.value;
    restore.hidden = !staged || stagedRole || workflowTree;
    restore.disabled = deleting;
    const binding = main?.binding;
    if (binding && !selectedTree) draft.inherited = binding;
    const source = root?.selection;
    const driver = controls.driver.value || source?.driver || (controls.model.value ? "native" : binding?.driver);
    const model = controls.model.value || (selectedTree ? source?.model ?? "等待同步" : binding?.model ?? (main?.message ? "待核对" : "Core 默认"));
    const staleEffort = updateEffort(driver, model, stagedRole || profiled || workflowTree);
    const mode = selectedTree ? `当前 · ${source?.requested_mode ?? "待核实"}` : "默认 · agent";
    if (controls.mode.options[0].text !== mode) controls.mode.options[0].text = mode;
    const selection = selected.map((name) => `${labels[name]} ${controls[name].value}`).join(" · ");
    const { trigger, label } = picker;
    const origin = !controls.model.value && binding ? sources[binding.basis] : "";
    const prefix = selectedTree ? "下一轮" : staged ? "本次" : "主模型";
    const display = draft.profile?.model || model;
    const name = display.slice(display.indexOf("/") + 1) || display;
    show(label, name);
    profileModel.disabled = deleting || workflowTree;
    if (draft.profile) {
      show(profileModel, `${draft.profile.ref.profile_id} · ${name}`);
      profileModel.title = draft.profile.label;
    }
    const role = controls.role.value || source?.role || (!selectedTree && "general");
    show(active, source ? `当前 · ${source.driver} · ${source.model}${root?.effort ? " · 强度 " + root.effort : ""} · 职责 ${source.role} · 生效模式 ${source.effective_mode}` : "");
    show(planned, draft.profile ? `恒星预检 · ${draft.profile.driver} · ${draft.profile.label}\n版本 ${draft.profile.ref.revision}`
      : [prefix, driver, model, origin, draft.effort && "强度 " + draft.effort.value, role && "职责 " + role, controls.mode.value || mode].filter(Boolean).join(" · "));
    trigger.title = [active.textContent, planned.textContent, selection, !staged && main?.message].filter(Boolean).join("\n");
    trigger.setAttribute("aria-label", `选择下一轮模型，${trigger.title}`);
    trigger.classList.toggle("staged", !!staged);
    const effective = draft.profile?.effectiveMode ?? (role === "explore" ? "plan" :
      controls.mode.value || source?.effective_mode || (selectedTree ? "" : "agent"));
    const changed = !!source && effective !== source.effective_mode;
    const bits = draft.profile?.permission ?? (!changed && !staged ? source?.effective_permission : undefined);
    const access = !effective ? "权限待核实" : effective === "plan" ? "只读" : bits === undefined ? "代理模式"
      : (bits & 1) ? "可写入" : "受限代理";
    show(permission, (changed ? "下轮 · " : "") + access);
    manual.title = [active.textContent, planned.textContent, bits !== undefined ? "权限位 " + bits : "", "模式、恒星、手填模型与回执"].filter(Boolean).join("\n");
    manual.setAttribute("aria-label", `${permission.textContent}，${manual.title}`);
    manual.classList.toggle("staged", changed || !!controls.role.value);
    const inherited = profiled ? "此会话沿用已绑定恒星和请求模式，普通续轮不能换模型。切换后端需先交接。"
      : selectedTree ? "留空沿用当前绑定，续轮不能更换根任务职责。" : "留空继承主模型及其后端，默认职责为 general。";
    show(note, stagedRole ? "恒星决定模型、模式和职责。清除恒星后可手动选择。" : capable ? `${inherited}手填模型时请核对后端和实例。explore 始终只读。`
      : "本次连接不支持轮次选择，可清除已暂存的选择。");

    const result = draft.sent;
    last.hidden = !result || !!(root && result.run_id !== root.run_id && result.previous !== root.run_id);
    if (!last.hidden && result) {
      show(sentIds, `树 ID ${result.tree_id}\n轮次 ID ${result.run_id}`);
      // The local receipt cannot override an archived or withheld message.
      if (result.input && hasInputHistory(connection)) result.input = "";
      show(sent, result.input);
    } else show(sent, "");
    const next = nextRequest();
    const preview = typeof next !== "string" && "prepare" in next;
    const waiting = draft.unresolvedAt !== undefined;
    if (root && draft.cancel && (root.run_id !== draft.cancel.run || root.state !== "running")) {
      delete draft.cancel;
    }
    const cancellation = draft.cancel;
    const cancelMessage = cancellation?.message && !root ? `轮次 ${cancellation.run} · ${cancellation.message}` : cancellation?.message;
    const drafting = root?.state === "running" && !waiting && !workflowTree && !deleting && session.caughtUp && !draft.sending;
    show(hint, staleEffort && typeof next !== "string" ? "请重选强度或恢复默认。"
      : typeof next === "string" ? (next === draft.error || drafting ? "" : next)
      : preview ? "先核对交接正文，确认后才会发送下一轮。"
      : (draft.profile?.driver ?? driver) === "antigravity" ? "Antigravity CLI 仅支持无额外系统规则的文本对话。需现场批准的操作默认拒绝，已有官方策略仍生效。"
      : video ? "可只发视频或附问题。需 Native Gemini 开启 videoInput，恒星须允许视频。最多 8 MiB、60 秒，追问时会回放原视频。"
      : draft.attachment ? "可只发图片。发送时上传原图，需 Native Chat 或 Responses 模型开启 imageInput，恒星也须允许图片。" : "");
    const delivery = root?.handoff_state === "unconfirmed" || root?.handoff_state === "pending" ? handoff.details.textContent : "";
    show(feedback, [draft.error, draft.cancelNotice, cancelMessage, delivery].filter(Boolean).join("\n"));
    check.hidden = !waiting && !draft.cancelNotice;
    check.disabled = connection.status !== "connected" || session.loading;
    if (!check.hidden) check.textContent = mustReopen() ? "重新核实会话"
      : waiting ? "已核实，恢复发送" : "已核实，关闭提示";
    cancel.hidden = root?.state !== "running" || !card.hidden;
    cancel.disabled = !canCancel();
    input.setAttribute("aria-label", workflowTree ? "未发送的普通草稿，只读" : selectedTree ? "下一轮草稿" : "新对话草稿");
    input.placeholder = root?.state === "running" ? "起草下一轮任务，当前轮结束后手动发送"
      : preview ? "输入任务，Ctrl+Enter 准备交接" : draft.attachment ? "添加说明（可选），Ctrl+Enter 发送附件" : "描述任务，Ctrl+Enter 发送";
    const action = preview ? "准备交接" : selectedTree ? "发送下一轮" : "新建并发送";
    send.title = `${action} (Ctrl+Enter)`;
    send.setAttribute("aria-label", action);
    send.disabled = !!staleEffort || typeof next === "string" || !hasInput(next.input);
  }

  for (const name of names) {
    const control = controls[name];
    control.oninput = () => {
      if (control.disabled || session.workflowTree || session.deleteBlocked) return;
      if (name === "driver" || name === "model" || name === "provider") delete draft.effort;
      if (control.value) draft.edits[name] = { value: control.value };
      else delete draft.edits[name];
      edited();
    };
  }
  reset.onclick = () => {
    if (reset.disabled) return;
    delete draft.effort;
    for (const name of choices) delete draft.edits[name];
    edited();
    settings.focus();
  };
  restore.onclick = () => {
    if (restore.hidden || restore.disabled || session.deleteBlocked || session.workflowTree || draft.profile) return;
    delete draft.effort;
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

  // A continuation only needs a catalog check for an explicit effort.
  // The original connection and frozen policy are always verified by Core.
  async function verifyModel(owner: ComposerDraft, current: () => boolean, inherited?: TurnModel) {
    const { profile, edits } = owner;
    if (profile) {
      try {
        const { result, canSelect } = await createProfileReader(session, current).preflight(profile.ref);
        if (!current()) return false;
        if (result.state === "allowed" && canSelect() && sameModel(profile, result.selection)
          && profile.effectiveMode === result.selection.effective_mode && profile.permission === result.selection.effective_permission) return true;
        profile.invalid = true;
        owner.error = "恒星的模型或准入条件已变化，草稿已保留。请重新预检并选用恒星。"
          + (result.state === "blocked" ? " " + (modelHint(result.reason) || result.reason) : "");
      } catch (error) {
        if (!current()) return false;
        if (profileRejected((error as BridgeError)?.code)) profile.invalid = true;
        owner.error = "无法复核恒星，草稿已保留。" + profileProblem(error);
      }
      return false;
    }
    const ref = edits.model?.value ?? (session.selectedTree ? owner.effort?.model : undefined);
    try {
      const checked = await catalogModel("running", current, ref);
      if (!current()) return false;
      if (owner.effort && (!checked || !sameModel(owner.effort, checked) || !checked.efforts?.includes(owner.effort.value))) {
        owner.error = "强度选项已变化，草稿已保留。请重新选择。";
        refreshModels();
        return false;
      }
      if (session.selectedTree) return true;
      if (!ref) {
        if (checked && inherited && sameModel(checked, inherited)) return true;
        owner.error = "主模型已变化，草稿已保留。请核对新主模型后再发送。";
        refreshMain(true);
      } else {
        if (checked && checked.driver === (edits.driver?.value ?? "native")) return true;
        owner.error = checked ? "模型与后端不符，请重新选择。" : "新会话目录中没有此模型键。请先在设置中保存或重新选择。";
      }
    } catch (error) {
      if (!current()) return false;
      // A manual selection is self-contained even without a readable catalog.
      if (ref && !owner.effort && (error as BridgeError)?.code !== "config_conflict") return true;
      owner.error = "无法核对新会话目录，草稿已保留。请刷新后重新发送。";
      if (!ref) refreshMain(true);
    }
    return false;
  }

  async function submit(params: StartTurnParams) {
    const { generation, connection, root, selectedTree } = session;
    if (session.workflowTree || session.deleteBlocked || draft.sending || draft.unresolvedAt !== undefined || connection.status !== "connected") return;
    const owner = draft;
    const { profile, attachment, revision, effort: submittedEffort } = owner;
    if (params.effort !== submittedEffort?.value) return;
    const submitted = { ...owner.edits };
    const inherited = !profile && !submitted.model && !selectedTree ? main?.binding : undefined;
    if (profile?.ref !== params.profile_ref || (attachment && params.handoff)) return;
    const ack = connection.negotiated;
    const ticketed = !!attachment || requiresTurnTicket(ack, params);
    const current = () => session.connection === connection && connection.negotiated === ack
      && generation === session.generation && params.workspace === session.workspace
      && session.selectedTree === selectedTree && session.root === root && !session.workflowTree
      && !session.deleteBlocked && !session.loading && (!selectedTree || (session.caughtUp
        && root?.tree_id === selectedTree && root.state !== "running" && !session.isRemoved(selectedTree)))
      && draft === owner && owner.revision === revision && owner.attachment === attachment
      && owner.profile === profile && (!profile || currentProfile(session, profile))
      && (!inherited || main?.binding === inherited)
      && names.every(key => owner.edits[key] === submitted[key]);
    if (document.activeElement === send) input.focus();
    owner.sending = true;
    delete owner.error;
    update();
    try {
      if (attachment) {
        const scope = selectedTree ? { workspace: params.workspace, tree_id: selectedTree } : { workspace: params.workspace };
        try {
          const media_id = await stageMedia(attachment, scope, { ack, current }, update);
          params.attachments = [{ media_id }];
        } catch (error) {
          const failure = error as BridgeError;
          const hint = mediaFailure(attachment, failure);
          if (owner.attachment === attachment || attachment.invalid && uncertainWrites.has(failure.code)) {
            owner.error = attachment.invalid || ["附件未就绪，本轮未投递。", hint, failure.code, failure.request_id].filter(Boolean).join(" · ");
          }
          return;
        }
      }
      // Check after any upload, immediately before submitting the reviewed draft.
      if (submittedEffort || !selectedTree && (profile || ack.capabilities.includes("config_catalog"))) {
        if (!current()) return;
        owner.checkingModel = true;
        update();
        if (!await verifyModel(owner, current, inherited) || !current()) return;
        owner.checkingModel = false;
        update();
      }
      const result = await start_turn({ params, ack, current });
      // Each edit has its own identity, including edits back to the same value.
      for (const name of Object.keys(submitted) as Field[]) {
        if (owner.edits[name] === submitted[name]) delete owner.edits[name];
      }
      if (owner.effort === submittedEffort) delete owner.effort;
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
      if ((error as BridgeError)?.code === "session_binding_missing" && selectedTree) {
        owner.readOnlyReason = writeError(error).message;
        return;
      }
      if ((profile?.driver ?? params.driver ?? root?.selection.driver) === "antigravity"
          && (error as BridgeError | null)?.code === "rules_error") {
        owner.error = "Antigravity CLI 无法接收额外系统规则。请核对全局和项目的 AGENTS.md 及恒星提示词。若需保留这些规则，请选择支持它们的模型。\n"
          + writeError(error).message;
        return;
      }
      if (ticketed) {
        const failure = error as BridgeError;
        const { code, request_id } = failure;
        const action = attachment ? "附件发送" : profile ? "恒星首发" : params.handoff ? "交接发送" : selectedTree ? "续轮" : "发送";
        const info = [code, request_id].filter(Boolean).join(" · ");
        if (uncertainWrites.has(code) || code === "protocol_error") {
          owner.unresolvedAt = generation;
          owner.error = action + "结果未知，请先在原项目或其他端核实，切勿重复发送。\n" + info;
        } else if (code === "write_not_submitted") {
          owner.error = "本轮未投递，请核对连接、草稿和选择。转义后完整请求也须符合 1 MiB 限制。";
        } else {
          if (profile && (code === "instance_changed" || profileRejected(code))) profile.invalid = true;
          if (profile && !attachment) {
            owner.error = "恒星首发被拒绝。" + profileProblem(error);
            return;
          }
          const hint = attachment ? mediaFailure(attachment, failure) : code === "modality_unsupported"
            ? "请核对模型、已绑定恒星和需要回放的历史附件。" : "";
          owner.error = [action + "被拒绝。", modelHint(code), hint || attachment?.invalid, info].filter(Boolean).join(" ");
        }
        return;
      }
      const { message, unknown } = writeError(error);
      owner.error = unknown ? `发送结果未知，请在最近会话或其他端核实，切勿重复发送。\n${message}` : message;
      if (unknown) owner.unresolvedAt = session.generation;
    } finally {
      owner.checkingModel = false;
      owner.sending = false;
      update();
    }
  }

  send.onclick = () => {
    if (send.disabled) return;
    const next = nextRequest();
    if (typeof next === "string" || !hasInput(next.input)) return;
    if (/[\uD800-\uDFFF]/u.test(next.input)) {
      draft.error = "正文包含无效的 Unicode 字符。";
      update();
      return;
    }
    if (new TextEncoder().encode(next.input).byteLength > 2 ** 20) {
      draft.error = "任务正文不能超过 1 MiB，请缩短后再发送。";
      update();
      return;
    }
    if ("prepare" in next) {
      if (document.querySelector("dialog:modal")) {
        draft.error = "请关闭当前面板，核对草稿后再准备交接。";
        update();
        return;
      }
      handoff.preview(next, draft);
    } else void submit(next);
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
    identity.textContent = `树 ID ${tree_id}\n轮次 ID ${run_id}`;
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
    const request = { run: run_id, message: "正在请求取消…", blocked: true };
    const owner = draft;
    owner.cancel = request;
    update();
    try {
      await cancel_run({ params: { tree_id, run_id } });
      request.message = "已请求取消，等待 Core 返回终态。";
    } catch (error) {
      const { message, unknown } = writeError(error);
      request.blocked = unknown;
      request.message = unknown ? "" : message;
      if (unknown) owner.cancelNotice = `取消结果未知，请核实树 ${tree_id} 的轮次 ${run_id}，切勿重复取消。\n${message}`;
    }
    update();
  };
  return { update, watchProfile, modelLinks: picker.links, refreshModels, forgetTree: (tree: string) => {
    profiledTrees.delete(tree);
    drafts.delete(tree);
    for (const blank of drafts.get("")?.values() ?? []) {
      if (blank.sent?.tree_id === tree) delete blank.sent;
    }
  } };
}
