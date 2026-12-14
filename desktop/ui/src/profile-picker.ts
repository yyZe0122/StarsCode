import { createProfileReader, profileDescription, profileProblem, profileReport, sameProfile, type WatchProfile } from "./profiles";
import { profileUsesAntigravity } from "./profile-types";
import type { ThreadSession } from "./session";
import { antigravityProblem, choices, currentProfile, element, profileAck, type Draft } from "./turn";
import type { ProfileSummary } from "./types";
import "./profile-picker.css";

const layers = { global: "全局", workspace: "工作区", project: "项目" };

export function createProfilePicker(session: ThreadSession, panel: HTMLElement, currentDraft: () => Draft,
  changed: () => void, watchProfile: WatchProfile, returnTo: HTMLElement) {
  const trigger = element("button", "", "quiet profile-trigger");
  trigger.setAttribute("aria-haspopup", "dialog");
  const clear = element("button", "清除恒星", "quiet profile-clear");
  let active: { valid: () => boolean; dismiss: () => void } | undefined;

  function update() {
    const { profile, sending, unresolvedAt } = currentDraft();
    const locked = !!sending || unresolvedAt !== undefined;
    trigger.hidden = !!session.selectedTree;
    trigger.disabled = locked || !profileAck(session);
    clear.hidden = trigger.hidden || !profile;
    clear.disabled = locked;
    trigger.classList.toggle("staged", !!profile);
    const stale = profile && !currentProfile(session, profile);
    const text = profile ? `${stale ? "重选恒星" : "恒星"} · ${profile.label}` : "选择恒星";
    if (trigger.textContent !== text) trigger.textContent = text;
    trigger.title = profile ? `${text}\n${profile.ref.revision}\n清除恒星后可选择模型、手填或更改模式。`
      : locked ? "核实发送结果后才能选择恒星。"
      : trigger.disabled ? "需要连接并支持恒星读取、预检和轮次选择。" : "选择新对话的恒星模板";
    if (active && !active.valid()) {
      active.dismiss();
      if (!trigger.hidden && trigger.disabled) {
        returnTo.focus();
      }
    }
  }

  clear.onclick = () => {
    const draft = currentDraft();
    if (clear.hidden || clear.disabled || !draft.profile) return;
    delete draft.profile;
    delete draft.error;
    changed();
    (trigger.disabled ? panel.querySelector<HTMLTextAreaElement>("#draft")! : trigger).focus();
  };

  function open() {
    const { workspace, generation, connection } = session;
    const negotiated = profileAck(session);
    const draft = currentDraft();
    const selected = draft.profile;
    if (!negotiated || active || trigger.hidden || trigger.disabled || draft.effort || choices.some(key => draft.edits[key])) return;
    const ack = negotiated;

    const dialog = element("dialog", "", "profile-picker");
    dialog.setAttribute("aria-label", "选择新对话恒星");
    const header = element("header");
    const path = element("span", workspace);
    path.title = workspace;
    const close = element("button", "关闭", "quiet");
    header.append(element("h2", "选择恒星"), path, close);
    const directory = element("section", "", "role-directory");
    const nav = element("nav");
    const count = element("span");
    count.setAttribute("role", "status");
    const refresh = element("button", "刷新", "quiet");
    nav.append(count, refresh);
    const list = element("ul");
    const pages = element("nav");
    const prev = element("button", "上一页", "quiet");
    const next = element("button", "下一页", "quiet");
    pages.append(prev, next);
    directory.append(nav, list, pages);
    const detail = element("section", "", "role-detail");
    detail.tabIndex = 0;
    detail.setAttribute("aria-label", "恒星详情与预检");
    const footer = element("footer");
    const status = element("span");
    status.setAttribute("role", "status");
    const choose = element("button", "选用此恒星", "primary");
    footer.append(status, choose);
    dialog.append(header, directory, detail, footer);
    panel.append(dialog);

    const valid = () => dialog.open && connection === session.connection && ack === profileAck(session)
      && workspace === session.workspace && generation === session.generation && !session.selectedTree
      && draft === currentDraft() && draft.profile === selected && !draft.sending && draft.unresolvedAt === undefined
      && !draft.effort && !choices.some(key => draft.edits[key]);
    function dismiss() {
      active = undefined;
      dialog.close();
      dialog.remove();
    }
    const cursors: (string | undefined)[] = [undefined];
    let epoch = 0;
    function begin() {
      const token = ++epoch;
      choose.disabled = true;
      choose.onclick = null;
      detail.scrollTop = 0;
      return createProfileReader(session, () => token === epoch && valid(), watchProfile(workspace));
    }

    async function inspect(row: ProfileSummary, button: HTMLButtonElement) {
      if (!valid() || !list.contains(button)) return;
      const reader = begin();
      list.querySelector("[aria-current]")?.removeAttribute("aria-current");
      button.setAttribute("aria-current", "true");
      detail.textContent = "正在核对有效版本并预检…";
      detail.focus();
      status.textContent = "仅检查文本输入和输出，不会发送任务。";
      try {
        const checked = await reader.preflight(row);
        if (!reader.current()) return;
        const { ref, profile, result, canSelect } = checked;
        detail.replaceChildren(element("h3", profile.display_name, "profile-name"), profileDescription(checked),
          profileReport(result, profile));
        const basis = result.basis === "running" ? "运行快照" : "配置预览";
        if (!canSelect() || result.state !== "allowed") {
          const state = result.state === "conditional" ? "有条件" : "不可选";
          status.textContent = `${basis} · ${state}。仅可选用预检允许、继承工作目录的恒星。`;
          return;
        }
        const { model, driver, effective_mode } = result.selection;
        const problem = (driver === "antigravity" || profileUsesAntigravity(profile)) && antigravityProblem(ack);
        if (problem) {
          status.textContent = problem;
          return;
        }
        const label = [layers[ref.scope], ref.profile_id, effective_mode, basis, model].join(" · ");
        status.textContent = `${basis} · 预检允许。请核对来源、提示词和权限。选用只修改草稿，发送时再次核准。`;
        choose.disabled = false;
        choose.onclick = () => {
          if (!canSelect()) return;
          dismiss();
          draft.profile = {
            ref, label, effectiveMode: effective_mode, permission: result.selection.effective_permission,
            driver, model, ack, workspace, generation,
          };
          delete draft.error;
          changed();
          returnTo.focus();
        };
      } catch (error) {
        if (!reader.current()) return;
        detail.replaceChildren(element("p", profileProblem(error), "feedback"));
        status.textContent = "无法选用，请刷新后重新核对。";
      }
    }

    function entry(row: ProfileSummary) {
      const item = element("li");
      const button = element("button", "", "quiet");
      const shadows = row.shadows?.map(scope => layers[scope]).join("、");
      const source = [layers[row.scope], "已启用", shadows && "遮蔽" + shadows,
        selected && sameProfile(selected.ref, row) && "已暂存"].filter(Boolean).join(" · ");
      button.append(element("strong", row.display_name), element("code", row.profile_id), element("span", source),
        element("code", row.revision.slice(0, 12)));
      button.title = `${row.profile_id}\n${row.revision}`;
      button.onclick = () => void inspect(row, button);
      item.append(button);
      return item;
    }

    async function load(index: number) {
      if (!valid()) return;
      const reader = begin();
      refresh.focus();
      prev.disabled = next.disabled = true;
      list.replaceChildren();
      list.scrollTop = 0;
      detail.textContent = "选择恒星，查看详情和预检结果。同名模板按项目、工作区、全局的顺序生效。";
      status.textContent = "项目恒星可能来自仓库，请核对初始提示词和权限。";
      count.textContent = "正在读取…";
      const after = cursors[index];
      try {
        const page = await reader.list(undefined, after);
        if (!reader.current()) return;
        cursors.length = index + 1;
        if (page.truncated) cursors.push(page.next_after_id);
        count.textContent = `第 ${index + 1} 页 · ${page.profiles.length} 项`;
        list.append(...page.profiles.map(entry));
        if (!page.profiles.length) detail.textContent = "本页没有有效模板。可在侧栏的“恒星与行星”中管理各层模板。";
        next.disabled = !page.truncated;
        next.onclick = () => void load(index + 1);
      } catch (error) {
        if (!reader.current()) return;
        count.textContent = "读取失败";
        detail.replaceChildren(element("p", profileProblem(error), "feedback"));
      }
      prev.disabled = !index;
      prev.onclick = () => void load(index - 1);
    }

    list.onkeydown = event => {
      if (event.isComposing || !(event.target instanceof HTMLButtonElement)) return;
      const item = event.target.parentElement!;
      const to = event.key === "ArrowDown" ? item.nextElementSibling : event.key === "ArrowUp" ? item.previousElementSibling
        : event.key === "Home" ? list.firstElementChild : event.key === "End" ? list.lastElementChild : null;
      if (!to) return;
      event.preventDefault();
      to.querySelector("button")!.focus();
    };
    close.onclick = () => {
      dismiss();
      changed();
      returnTo.focus();
    };
    dialog.oncancel = event => {
      event.preventDefault();
      close.click();
    };
    refresh.onclick = () => void load(0);
    active = { valid, dismiss };
    dialog.showModal();
    void load(0);
  }

  return { trigger, clear, open, update };
}
