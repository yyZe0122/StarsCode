import { validAmendmentModel } from "./workflow-model-choice";
import { t } from "./i18n";
import { supportsShared, validCatalogContinuity } from "./shared-wire";
import { continuityDetails, handoffHint } from "./handoff-capabilities";
import { modelActions, modelClose } from "./choice";
import type { ModelItem, TurnModel } from "./model-candidates";
import { modelChoiceDirectory, requestModelCreation, type ModelChoiceOptions, type ModelSelection } from "./model-choice";
import type { ThreadSession } from "./session";
import { antigravityProblem, choices, element, requiresPlan, resumeCheckUnavailable, rootRoleError, type Draft } from "./turn";
import type { CatalogItem, Failure, HandoffSelection, Negotiated } from "./types";

export interface ProviderRepair {
  current(): boolean;
  provider_id: string;
  driver: string;
  credentials: boolean;
  failure?: Failure;
}

const reasons = new Map([
  ["instance_disabled", t("提供方已停用", "Provider disabled")],
  ["strict_plan_unsupported", t("不支持严格只读", "Strict read-only mode unsupported")],
  ["permission_unsupported", t("不支持所需权限", "Required permissions unsupported")],
  ["approval_unavailable", t("审批通道不可用", "Approval channel unavailable")],
  ["persistent_required", t("需要持久 Core", "Requires persistent Core")],
  ["acp_profile_required", t("缺少 ACP 配置", "Missing ACP profile")],
  ["invalid_selection", t("模型引用无效", "Invalid model reference")],
  ["unknown_driver", t("后端未注册", "Driver not registered")],
  ["resume_unsupported", t("不支持原绑定续聊", "Cannot continue with the current binding")],
  ["resume_unavailable", t("无法恢复原会话", "Cannot resume the original session")],
  ["handoff_unsupported", t("不支持交接", "Handoff unsupported")],
  ["empty_rules_required", t("合并后的规则须为空", "Merged rules must be empty")],
  ["verified_rule_free_session", t("须核实原会话未接收过规则", "Verify that the original conversation has never received rules")],
  ["acp_resume_required", t("须由程序声明支持恢复会话", "The program must advertise session recovery")],
]);

export function turnAction(source: HandoffSelection | undefined, model: string | undefined, handoff: boolean, direct: boolean) {
  if (handoff) return direct ? t("交接文字并发送", "Hand off text and send") : t("准备交接", "Prepare handoff");
  if (!source) return t("新建并发送", "Create and send");
  return source.driver === "native" && model && model !== source.model
    ? t("Native 换模并发送", "Switch Native model and send") : t("原绑定续聊", "Continue with current binding");
}

export function admission(item: CatalogItem, source: HandoffSelection | undefined, draft: Draft,
  ack: Negotiated, profiled: boolean, takeover = false, sameLocked = false) {
  const { edits } = draft;
  const { driver, model, capabilities } = item;
  const valid = validCatalogContinuity(capabilities, ack);
  const replace = valid && !profiled && !takeover && !sameLocked && source?.driver === driver && source.model === model && supportsShared(ack)
    && capabilities.continuity?.resume.reason === "resume_unavailable";
  const handoff = source && (replace || source.driver !== driver || ((takeover || driver !== "native") && (model ?? source.model) !== source.model));
  const use = handoff ? "handoff" : source ? "resume" : "root";
  const checks = [capabilities[use]];
  const role = edits.role?.value ?? source?.role;
  if (role === "explore") checks.push(capabilities.explore);
  if (requiresPlan(draft, source, profiled)) checks.push(capabilities.plan);
  const blocks: string[] = [];
  if (!valid) blocks.push(t("交接能力不一致，请重新连接", "Handoff capabilities disagree. Reconnect."));
  if (handoff && capabilities.handoff.state === "blocked" && valid && capabilities.root.state === "allowed") {
    if (capabilities.continuity?.text_context.state === "blocked") blocks.push(t("无法接收文字上下文，请另选模型", "Cannot receive text context. Choose another model."));
    if (capabilities.continuity?.delivery_receipt.state === "blocked") blocks.push(t("无法确认投递，请另选模型", "Cannot confirm delivery. Choose another model."));
  }
  const unavailable = driver === "antigravity" && antigravityProblem(ack);
  if (unavailable) blocks.push(unavailable);
  else if (!ack.capabilities.includes("core")) blocks.push(t("本次连接不支持轮次选择", "This connection cannot change turn settings"));
  const roleError = rootRoleError(edits.role?.value, handoff ? source.role : undefined);
  if (roleError) blocks.push(roleError);
  if (takeover && !handoff) blocks.push(t("请换用不同模型接手", "Choose a different model for handoff"));
  if (handoff) {
    if (!ack.capabilities.includes("core")) blocks.push(t("本次连接不支持交接", "This connection does not support handoff"));
    else if (!source.backend_ref) blocks.push(t("须先核实原绑定", "Verify the source binding first"));
  }
  const state = blocks.length || checks.some((c) => c.state === "blocked") ? "blocked"
    : checks.some((c) => c.state === "conditional") ? "conditional" : "allowed";
  const codes = new Set(checks.flatMap((c) => [c.reason, ...(c.conditions ?? [])]));
  const details = [...codes].filter((code) => code !== "supported").map(code => handoff && code === "resume_unsupported" ? resumeCheckUnavailable : reasons.get(code) ?? code);
  const label = { allowed: t("允许", "Allowed"), conditional: t("有条件", "Conditional"), blocked: t("阻断", "Blocked") }[state];
  return {
    state, label, handoff: !!handoff, replace,
    details: [...blocks, ...details].join(t("，", ", ")), codes: [...codes].join(" · "),
  };
}

export function createModelPicker(session: ThreadSession, currentDraft: () => Draft, profiledTrees: ReadonlySet<string>, input: HTMLTextAreaElement,
  choose: (selection: ModelSelection, item: ModelItem) => void, manual: () => void, inherited: () => TurnModel | undefined,
  resetEffort: () => void, problem: (message: string) => void, takingOver: () => boolean) {
  const trigger = element("button", "", "quiet model-trigger");
  const option = element("button", "", "choice-trigger turn-model");
  const label = element("span");
  const level = element("span", "", "model-level");
  trigger.append(label, level);
  const menu = element("section", "", "model-picker");
  menu.popover = "auto";
  menu.setAttribute("role", "dialog");
  menu.setAttribute("aria-label", t("选择下一轮模型", "Choose the next model"));
  trigger.popoverTargetElement = option.popoverTargetElement = menu;
  option.setAttribute("aria-haspopup", "dialog");
  let active: (() => boolean) | undefined;
  let sourceCurrent: () => boolean;
  let directory: ReturnType<typeof modelChoiceDirectory> | undefined;
  let opening = 0;
  const shortcuts = element("nav", "", "model-shortcuts");
  shortcuts.setAttribute("aria-label", t("模型设置", "Model settings"));
  const add = element("button", t("添加模型", "Add model"), "quiet");
  const manage = element("button", t("模型与连接", "Models & connections"), "quiet");
  const state = element("span");
  for (const button of [add, manage]) {
    button.setAttribute("aria-haspopup", "dialog");
    button.setAttribute("aria-controls", "settings-panel");
  }

  const focus = () => (trigger.disabled ? input : trigger).focus({ preventScroll: true });
  function navigate(open: (current: () => boolean) => void) {
    return (event: MouseEvent) => {
      if (event.detail > 1 || !active?.()) return;
      menu.hidePopover();
      focus();
      open(sourceCurrent);
    };
  }

  function update() {
    if (active && !active()) menu.hidePopover();
    else directory?.refreshOptions();
  }

  function close() {
    menu.hidePopover();
    (option.closest(":popover-open") ? option : trigger).focus({ preventScroll: true });
  }
  menu.onkeydown = event => {
    if (event.key !== "Escape" || event.defaultPrevented) return;
    event.preventDefault();
    if (event.isComposing || event.keyCode === 229 || event.repeat) return;
    if (directory) directory.backOrClose();
    else close();
  };
  menu.onbeforetoggle = (event) => {
    if (event.newState === "closed") {
      active = undefined;
      directory?.close();
      directory = undefined;
      menu.replaceChildren();
      return;
    }
    const opener = option.closest(":popover-open") ? option : trigger;
    const id = ++opening;
    const { generation, connection, workspace, selectedTree, root, caughtUp } = session;
    const draft = currentDraft();
    const profile = draft.profile;
    const takeover = draft.takeover || takingOver();
    if (trigger.disabled || session.deleteBlocked || session.workflowTree) {
      event.preventDefault();
      return;
    }
    const profiled = profiledTrees.has(selectedTree);
    const effortLocked = root?.effort_locked;
    const edits = { ...draft.edits };
    const source = root?.selection;
    const { revision, effort } = draft;
    // A settings dialog can outlive the popover. A changed owner, draft,
    // binding or connection invalidates both the menu and any settings reply.
    const owner = () => opening === id && connection === session.connection && generation === session.generation
      && workspace === session.workspace && selectedTree === session.selectedTree && root?.run_id === session.root?.run_id
      && source === session.root?.selection && caughtUp === session.caughtUp && draft === currentDraft()
      && revision === draft.revision && effort === draft.effort && profile === draft.profile && !session.deleteBlocked && !session.workflowTree
      && !trigger.disabled
      && effortLocked === session.root?.effort_locked && profiled === profiledTrees.has(selectedTree)
      && choices.every((key) => edits[key] === draft.edits[key]);
    const valid = (): boolean => active === valid && owner();
    sourceCurrent = owner;
    active = valid;

    const header = element("div", "", "model-header");
    const title = element("h3", selectedTree ? t("选择下一轮模型", "Choose the next model") : t("选择本次模型", "Choose model for this turn"));
    const readOnly = connection.status === "connected" && !connection.negotiated.capabilities.includes("core");
    const byHand = element("button", readOnly ? t("查看或清除选择", "View or clear selection") : t("高级设置", "Advanced settings"), "quiet");
    byHand.onclick = () => {
      if (!valid()) return;
      menu.hidePopover();
      manual();
    };
    header.append(title);
    if (effort) {
      const restore = element("button", t("恢复默认强度", "Reset effort"), "quiet");
      restore.onclick = () => {
        if (!valid()) return;
        close();
        resetEffort();
      };
      header.append(restore);
    }
    header.append(byHand, modelClose(close));
    const status = element("p", "", "catalog-status");
    status.setAttribute("role", "status");
    const actions = modelActions(close);
    shortcuts.replaceChildren(add, manage, state, actions);
    const hint = element("div", "", "turn-recipient handoff-hint");
    menu.replaceChildren(header, element("div", trigger.title, "turn-recipient"), hint, status, shortcuts);
    if (connection.status !== "connected" || !connection.negotiated.capabilities.includes("profiles")) {
      status.textContent = readOnly ? t("本次连接不支持模型目录和轮次选择。已保留草稿。",
        "This connection does not support the model catalog or turn settings. Your draft is safe.")
        : t("当前无法读取模型目录。可手填后端和完整的 provider/model。",
          "Model catalog unavailable. Enter the driver and full provider/model manually.");
      return;
    }
    if (selectedTree && !caughtUp) {
      status.textContent = t("请在会话同步后重新打开模型目录。", "Reopen the model catalog once the conversation is in sync.");
      return;
    }
    const ack = connection.negotiated;
    const assess = (item: ModelItem) => admission(item, source, draft, ack, profiled, takeover, !!effortLocked || session.currentAgent === "kimi-code");
    const binding = source ?? (profile?.automatic ? undefined : profile ?? inherited());
    const model = edits.model?.value ?? binding?.model;
    const driver = edits.driver?.value ?? source?.driver ?? (edits.model ? "native" : binding?.driver);
    const value: Partial<ModelSelection> = { ...(driver && { driver }), ...(model && { model }),
      ...(edits.provider && { provider: edits.provider.value }), ...(effort && { effort: effort.value }) };
    const options: ModelChoiceOptions = {
      ack, current: owner, readOnly, continuation: !!selectedTree, view: "running", value,
      manual: validAmendmentModel,
      effortMode: selectedTree && effortLocked !== false ? "inherit" : "turn",
      discover: true, canCreate: true,
      allow: item => assess(item).state !== "blocked",
      onHighlight(button) { hint.textContent = button.getAttribute("aria-description") ?? ""; },
      describe(item, button) {
        const decision = assess(item);
        if (item.capabilities.continuity) button.title = continuityDetails(item.capabilities.continuity);
        if (!button.disabled && decision.handoff && !profiled && !effortLocked && supportsShared(ack)) {
          button.classList.add("handoff-option");
          button.setAttribute("aria-description", handoffHint(ack, item.capabilities.continuity));
        }
        const active = source && source.driver === item.driver && source.model === item.model;
        const next = item.model === edits.model?.value && item.driver === driver;
        const action = decision.state !== "blocked" && turnAction(source, item.model, decision.handoff, !decision.replace && !takeover && !profiled && supportsShared(ack));
        return [item.driver, active && t("当前", "Current"), next && t("拟用", "Planned"), decision.label, action, decision.details].filter(Boolean).join(" · ");
      },
      onPick(selection, item) {
        choose(selection, item);
        (opener === trigger ? input : opener).focus({ preventScroll: true });
      },
    };
    directory = modelChoiceDirectory(options, { trigger: opener, close, current: valid }, provider => {
      if (!valid()) return;
      close();
      requestModelCreation(options, provider, () => trigger.focus({ preventScroll: true }), problem);
    });
    status.replaceWith(directory.root);
    actions.replaceWith(directory.actions);
    void directory.load();
  };
  const links = { add, manage, state, navigate, focus, locate: undefined as ((target: ProviderRepair) => void) | undefined };
  return { trigger, option, label, level, menu, update, links };
}
