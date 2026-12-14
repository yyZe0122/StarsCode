import { createModelDirectory } from "./model-candidates";
import type { ThreadSession } from "./session";
import { antigravityProblem, choices, element, rootRoleError, unsupportedHandoff, type Draft } from "./turn";
import type { CatalogItem, HandoffSelection, Negotiated } from "./types";

const reasons = new Map([
  ["strict_plan_unsupported", "不支持严格只读"],
  ["permission_unsupported", "不支持所需权限"],
  ["approval_unavailable", "审批通道不可用"],
  ["persistent_required", "需要持久 Core"],
  ["acp_profile_required", "缺少 ACP 配置"],
  ["invalid_selection", "模型引用无效"],
  ["unknown_driver", "后端未注册"],
  ["resume_unsupported", "不支持续轮"],
  ["handoff_unsupported", "不支持交接"],
  ["empty_rules_required", "合并后的规则须为空"],
  ["verified_rule_free_session", "须核实原会话未接收过规则"],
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
  const purpose = [handoff ? "交接" : source ? "续轮" : "新建", role === "explore" ? "explore" : mode];
  const blocks: string[] = [];
  const unavailable = driver === "antigravity" && antigravityProblem(ack);
  if (unavailable) blocks.push(unavailable);
  else if (!ack.capabilities.includes("turn_selection")) blocks.push("本次连接不支持轮次选择");
  const roleError = rootRoleError(edits.role?.value, source?.role);
  if (roleError) blocks.push(roleError);
  if (profiled && source && !handoff && model && model !== source.model) {
    blocks.push("已绑定恒星的普通续轮不能更换模型");
  }
  if (handoff) {
    const blocked = unsupportedHandoff(source.driver, driver);
    if (blocked) blocks.push(blocked);
    else if (!ack.capabilities.includes("turn_handoff")) blocks.push("本次连接不支持交接");
    else if (!source.backend_ref) blocks.push("须先核实源绑定");
  }
  const state = blocks.length || checks.some((c) => c.state === "blocked") ? "blocked"
    : checks.some((c) => c.state === "conditional") ? "conditional" : "allowed";
  const codes = new Set(checks.flatMap((c) => [c.reason, ...(c.conditions ?? [])]));
  const details = [...codes].filter((code) => code !== "supported").map((code) => reasons.get(code) ?? code);
  const label = { allowed: "允许", conditional: "有条件", blocked: "阻断" }[state];
  return {
    state, label: [label, ...purpose].join(" · "),
    details: [...blocks, ...details].join("，"), codes: [...codes].join(" · "),
  };
}

export function createModelPicker(session: ThreadSession, currentDraft: () => Draft, profiledTrees: ReadonlySet<string>, input: HTMLTextAreaElement,
  choose: (driver: string, model: string, provider: string) => void, manual: () => void) {
  const trigger = element("button", "", "quiet model-trigger");
  const label = element("span");
  trigger.append(label);
  const menu = element("section", "", "model-picker");
  menu.popover = "auto";
  menu.setAttribute("aria-label", "选择下一轮模型");
  trigger.popoverTargetElement = menu;
  let active: (() => boolean) | undefined;
  let directory: ReturnType<typeof createModelDirectory> | undefined;
  const shortcuts = element("nav", "", "model-shortcuts");
  shortcuts.setAttribute("aria-label", "模型设置");
  const add = element("button", "添加模型", "quiet");
  const manage = element("button", "管理已添加", "quiet");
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
    const title = element("h3", selectedTree ? "选择下一轮模型" : "选择本次模型");
    const readOnly = connection.status === "connected" && !connection.negotiated.capabilities.includes("turn_selection");
    const byHand = element("button", readOnly ? "查看或清除选择" : selectedTree ? "模式与手填" : "恒星、模式与手填", "quiet");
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
      status.textContent = readOnly ? "本次连接不支持模型目录和轮次选择。已保留草稿。"
        : "当前无法读取模型目录。可手填后端和完整的 provider/model。";
      return;
    }
    if (selectedTree && !caughtUp) {
      status.textContent = "请在会话同步后重新打开模型目录。";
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
        if (model === main) tags.push(selectedTree ? "新对话主模型" : "主模型");
        if (source && source.driver === driver && source.model === model) tags.push("生效");
        if (model === edits.model?.value && driver === (edits.driver?.value ?? source?.driver ?? "native")) {
          tags.push("下一轮");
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
