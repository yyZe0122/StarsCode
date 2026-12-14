import { t } from "./i18n";
import { createModelDirectory } from "./model-candidates";
import type { ThreadSession } from "./session";
import { antigravityProblem, choices, element, rootRoleError, unsupportedHandoff, type Draft } from "./turn";
import type { CatalogItem, HandoffSelection, Negotiated } from "./types";

const reasons = new Map([
  ["strict_plan_unsupported", t("不支持严格只读", "Strict read-only mode unsupported")],
  ["permission_unsupported", t("不支持所需权限", "Required permissions unsupported")],
  ["approval_unavailable", t("审批通道不可用", "Approval channel unavailable")],
  ["persistent_required", t("需要持久 Core", "Requires persistent Core")],
  ["acp_profile_required", t("缺少 ACP 配置", "Missing ACP profile")],
  ["invalid_selection", t("模型引用无效", "Invalid model reference")],
  ["unknown_driver", t("后端未注册", "Driver not registered")],
  ["resume_unsupported", t("不支持续轮", "Resume unsupported")],
  ["handoff_unsupported", t("不支持交接", "Handoff unsupported")],
  ["empty_rules_required", t("合并后的规则须为空", "Merged rules must be empty")],
  ["verified_rule_free_session", t("须核实原会话未接收过规则", "Verify that the original conversation has never received rules")],
]);

function admission(item: CatalogItem, source: HandoffSelection | undefined, edits: Draft["edits"],
  ack: Negotiated, profiled: boolean) {
  const { driver, model, capabilities } = item;
  const handoff = source && (source.driver !== driver || (driver !== "native" && (model ?? source.model) !== source.model));
  const use = handoff ? "handoff" : source ? "resume" : "root";
  const checks = [capabilities[use]];
  const role = edits.role?.value ?? source?.role;
  const mode = edits.mode?.value ?? (source?.effective_mode === "plan" ? "plan" : source?.requested_mode ?? "agent");
  if (role === "explore") checks.push(capabilities.explore);
  if (mode === "plan") checks.push(capabilities.plan);
  const purpose = [handoff ? t("交接", "Handoff") : source ? t("续轮", "Next turn") : t("新建", "New"), role === "explore" ? "explore" : mode];
  const blocks: string[] = [];
  const unavailable = driver === "antigravity" && antigravityProblem(ack);
  if (unavailable) blocks.push(unavailable);
  else if (!ack.capabilities.includes("turn_selection")) blocks.push(t("本次连接不支持轮次选择", "This connection cannot change turn settings"));
  const roleError = rootRoleError(edits.role?.value, source?.role);
  if (roleError) blocks.push(roleError);
  if (profiled && source && !handoff && model && model !== source.model) {
    blocks.push(t("已绑定恒星的普通续轮不能更换模型", "A conversation bound to a star cannot switch models on a regular turn"));
  }
  if (handoff) {
    const blocked = unsupportedHandoff(source.driver, driver);
    if (blocked) blocks.push(blocked);
    else if (!ack.capabilities.includes("turn_handoff")) blocks.push(t("本次连接不支持交接", "This connection does not support handoff"));
    else if (!source.backend_ref) blocks.push(t("须先核实源绑定", "Verify the source binding first"));
  }
  const state = blocks.length || checks.some((c) => c.state === "blocked") ? "blocked"
    : checks.some((c) => c.state === "conditional") ? "conditional" : "allowed";
  const codes = new Set(checks.flatMap((c) => [c.reason, ...(c.conditions ?? [])]));
  const details = [...codes].filter((code) => code !== "supported").map((code) => reasons.get(code) ?? code);
  const label = { allowed: t("允许", "Allowed"), conditional: t("有条件", "Conditional"), blocked: t("阻断", "Blocked") }[state];
  return {
    state, label: [label, ...purpose].join(" · "),
    details: [...blocks, ...details].join(t("，", ", ")), codes: [...codes].join(" · "),
  };
}

export function createModelPicker(session: ThreadSession, currentDraft: () => Draft, profiledTrees: ReadonlySet<string>, input: HTMLTextAreaElement,
  choose: (driver: string, model: string, provider: string) => void, manual: () => void) {
  const trigger = element("button", "", "quiet model-trigger");
  const label = element("span");
  trigger.append(label);
  const menu = element("section", "", "model-picker");
  menu.popover = "auto";
  menu.setAttribute("aria-label", t("选择下一轮模型", "Choose the next model"));
  trigger.popoverTargetElement = menu;
  let active: (() => boolean) | undefined;
  let directory: ReturnType<typeof createModelDirectory> | undefined;
  const shortcuts = element("nav", "", "model-shortcuts");
  shortcuts.setAttribute("aria-label", t("模型设置", "Model settings"));
  const add = element("button", t("添加模型", "Add model"), "quiet");
  const manage = element("button", t("管理已添加", "Saved connections"), "quiet");
  const state = element("span");
  shortcuts.append(add, manage, state);
  for (const button of [add, manage]) {
    button.setAttribute("aria-haspopup", "dialog");
    button.setAttribute("aria-controls", "settings-panel");
  }

  function navigate(open: () => void) {
    return (event: MouseEvent) => {
      if (event.detail > 1 || !active?.()) return;
      menu.hidePopover();
      input.focus({ preventScroll: true });
      open();
    };
  }

  function update() {
    if (active && !active()) menu.hidePopover();
  }

  menu.ontoggle = (event) => {
    if (event.newState === "closed") menu.replaceChildren();
  };
  menu.onbeforetoggle = (event) => {
    if (event.newState === "closed") {
      active = undefined;
      directory?.close();
      directory = undefined;
      return;
    }
    const { generation, connection, workspace, selectedTree, root, caughtUp } = session;
    const draft = currentDraft();
    if (draft.profile || session.deleteBlocked || session.workflowTree) {
      event.preventDefault();
      return;
    }
    const profiled = root?.effort_locked ?? profiledTrees.has(selectedTree);
    const edits = { ...draft.edits };
    const source = root?.selection;
    // Keep a page across stream deltas, never across a new target, binding or ACK.
    const valid = (): boolean => active === valid && connection === session.connection && generation === session.generation
      && workspace === session.workspace && selectedTree === session.selectedTree && root?.run_id === session.root?.run_id
      && source === session.root?.selection && caughtUp === session.caughtUp && draft === currentDraft()
      && !draft.profile && !session.deleteBlocked && !session.workflowTree && profiled === (session.root?.effort_locked ?? profiledTrees.has(selectedTree))
      && choices.every((key) => edits[key] === draft.edits[key]);
    active = valid;

    const header = element("div", "", "model-header");
    const title = element("h3", selectedTree ? t("选择下一轮模型", "Choose the next model") : t("选择本次模型", "Choose model for this turn"));
    const readOnly = connection.status === "connected" && !connection.negotiated.capabilities.includes("turn_selection");
    const byHand = element("button", readOnly ? t("查看或清除选择", "View or clear selection") : selectedTree ? t("模式与手填", "Mode and manual entry") : t("恒星、模式与手填", "Star, mode and manual entry"), "quiet");
    byHand.onclick = () => {
      if (!valid()) return;
      menu.hidePopover();
      manual();
    };
    header.append(title, byHand);
    const status = element("p", "", "catalog-status");
    status.setAttribute("role", "status");
    menu.replaceChildren(header, status, shortcuts);
    if (connection.status !== "connected" || !connection.negotiated.capabilities.includes("config_catalog")) {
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
    directory = createModelDirectory({
      ack, current: valid, readOnly, continuation: !!selectedTree, view: "running",
      row(item, main) {
        const { model, driver, provider_id, name } = item;
        const button = element("button");
        const decision = admission(item, source, edits, ack, profiled);
        button.disabled = decision.state === "blocked";
        button.dataset.state = decision.state;
        button.title = decision.codes;
        const tags = [driver, item.source];
        if (model === main) tags.push(selectedTree ? t("新对话主模型", "New conversation main model") : t("主模型", "Main model"));
        if (source && source.driver === driver && source.model === model) tags.push(t("生效", "Active"));
        if (model === edits.model?.value && driver === (edits.driver?.value ?? source?.driver ?? "native")) {
          tags.push(t("下一轮", "Next turn"));
          button.setAttribute("aria-current", "true");
        }
        if (name) tags.push(name);
        button.append(element("bdi", model, "model-ref"), element("span", decision.label, "model-decision"),
          element("span", tags.join(" · "), "model-info"));
        if (decision.details) button.append(element("span", decision.details, "model-reason"));
        button.onclick = () => {
          if (!valid() || button.disabled) return;
          menu.hidePopover();
          choose(driver, model, provider_id);
          trigger.focus();
        };
        return button;
      },
    });
    status.replaceWith(directory.root);
    void directory.load();
  };
  return { trigger, label, menu, update, links: { add, manage, state, navigate } };
}
