import { t, locale } from "./i18n";
import { failureCapsule, failureOf } from "./failure";
import { createProfileReader, profileDescription, profileProblem, profileReport, sameProfile, type WatchProfile } from "./profiles";
import { profileUsesAntigravity } from "./profile-types";
import type { ThreadSession } from "./session";
import { antigravityProblem, automaticStarHint, choices, currentProfile, element, profileAck, type Draft } from "./turn";
import type { ProfileSummary } from "./types";
import "./profile-picker.css";

const layers = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };

export function createProfilePicker(session: ThreadSession, panel: HTMLElement, currentDraft: () => Draft,
  changed: () => void, watchProfile: WatchProfile, returnTo: HTMLElement) {
  const trigger = element("button", "", "quiet profile-trigger");
  trigger.setAttribute("aria-haspopup", "dialog");
  const clear = element("button", t("清除恒星", "Clear star"), "quiet profile-clear");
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
    const text = profile ? `${stale ? t("重选恒星", "Reselect star") : t("恒星", "Star")} · ${profile.label}` : t("选择恒星", "Choose star");
    if (trigger.textContent !== text) trigger.textContent = text;
    trigger.title = profile ? (locale === "zh-CN"
      ? `${text}\n${profile.ref.revision}\n清除恒星后可选择模型、手填或更改模式。`
      : `${text}\n${profile.ref.revision}\nClear the star to choose a model, enter settings manually or change the mode.`)
      : locked ? t("核实发送结果后才能选择恒星。", "Verify the previous submission before choosing a star.")
      : trigger.disabled ? t("需要连接并支持恒星读取、预检和轮次选择。",
        "Connect to a Core that supports reading stars, preflight checks and turn selection.") : t("选择新对话的恒星模板", "Choose a star template for a new conversation");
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
    dialog.setAttribute("aria-label", t("选择新对话恒星", "Choose a star for a new conversation"));
    const header = element("header");
    const path = element("span", workspace);
    path.title = workspace;
    const close = element("button", t("关闭", "Close"), "quiet");
    header.append(element("h2", t("选择恒星", "Choose star")), path, close);
    const directory = element("section", "", "role-directory");
    const nav = element("nav");
    const count = element("span");
    count.setAttribute("role", "status");
    const refresh = element("button", t("刷新", "Refresh"), "quiet");
    nav.append(count, refresh);
    const list = element("ul");
    const pages = element("nav");
    const prev = element("button", t("上一页", "Previous"), "quiet");
    const next = element("button", t("下一页", "Next"), "quiet");
    pages.append(prev, next);
    directory.append(nav, list, pages);
    const detail = element("section", "", "role-detail");
    detail.tabIndex = 0;
    detail.setAttribute("aria-label", t("恒星详情与预检", "Star details and preflight"));
    const footer = element("footer");
    const status = element("span");
    status.setAttribute("role", "status");
    const choose = element("button", t("选用此恒星", "Use this star"), "primary");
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
      detail.textContent = t("正在核对有效版本并预检…", "Checking the active version and running preflight…");
      detail.focus();
      status.textContent = t("仅检查文本输入和输出，不会发送任务。", "This checks text input and output only. No task will be sent.");
      try {
        const checked = await reader.preflight(row);
        if (!reader.current()) return;
        const { ref, profile, result, canSelect } = checked;
        detail.replaceChildren(element("h3", profile.display_name, "profile-name"), profileDescription(checked),
          profileReport(result, profile));
        const basis = result.basis === "running" ? t("运行快照", "Running snapshot") : t("配置预览", "Configuration preview");
        if (!canSelect() || result.state !== "allowed") {
          const state = result.state === "conditional" ? t("有条件", "Conditional") : t("不可选", "Unavailable");
          status.textContent = (locale === "zh-CN"
            ? `${basis} · ${state}。仅可选用预检允许、继承工作目录的恒星。`
            : `${basis} · ${state}. Only stars that pass preflight and inherit the working directory are eligible.`);
          return;
        }
        const { model, driver, effective_mode } = result.selection;
        const problem = (driver === "antigravity" || profileUsesAntigravity(profile)) && antigravityProblem(ack);
        if (problem) {
          status.textContent = problem;
          return;
        }
        const automatic = profile.binding.slot === "default";
        const label = [layers[ref.scope], ref.profile_id, effective_mode, basis, automatic ? t("自动选择", "Automatic") : model].join(" · ");
        status.textContent = (locale === "zh-CN"
          ? `${basis} · 预检允许。请核对来源、提示词和权限。选用只修改草稿，发送时再次核准。`
          : `${basis} · Preflight passed. Check the source, prompt and permissions. Selecting a star only updates the draft. Core checks again when you send.`);
        if (automatic) status.textContent += " " + automaticStarHint;
        choose.disabled = false;
        choose.onclick = () => {
          if (!canSelect()) return;
          dismiss();
          draft.profile = {
            ref, label, automatic, effectiveMode: effective_mode, permission: result.selection.effective_permission,
            driver, model, ack, workspace, generation, inputs: profile.input_modalities,
          };
          delete draft.error;
          changed();
          returnTo.focus();
        };
      } catch (error) {
        if (!reader.current()) return;
        detail.replaceChildren(element("p", profileProblem(error), "feedback"));
        const failure = failureOf(error);
        if (failure) detail.append(failureCapsule(failure));
        status.textContent = t("无法选用，请刷新后重新核对。", "Cannot select this star. Refresh and check again.");
      }
    }

    function entry(row: ProfileSummary) {
      const item = element("li");
      const button = element("button", "", "quiet");
      const shadows = row.shadows?.map(scope => layers[scope]).join(t("、", ", "));
      const source = [layers[row.scope], t("已启用", "Active"), shadows && t("遮蔽", "Overrides ") + shadows,
        selected && sameProfile(selected.ref, row) && t("已暂存", "Selected in draft")].filter(Boolean).join(" · ");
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
      detail.textContent = t("选择恒星，查看详情和预检结果。同名模板按项目、工作区、全局的顺序生效。",
        "Choose a star to see details and preflight results. For matching IDs, Project takes precedence over Workspace, then Global.");
      status.textContent = t("项目恒星可能来自仓库，请核对初始提示词和权限。",
        "Project stars may come from the repository. Check the initial prompt and permissions.");
      count.textContent = t("正在读取…", "Loading…");
      const after = cursors[index];
      try {
        const page = await reader.list(undefined, after);
        if (!reader.current()) return;
        cursors.length = index + 1;
        if (page.truncated) cursors.push(page.next_after_id);
        count.textContent = (locale === "zh-CN"
          ? `第 ${index + 1} 页 · ${page.profiles.length} 项`
          : `Page ${index + 1} · Items ${page.profiles.length}`);
        list.append(...page.profiles.map(entry));
        if (!page.profiles.length) detail.textContent = t("本页没有有效模板。可在侧栏的“恒星与行星”中管理各层模板。",
          "No active templates on this page. Manage templates by scope under Stars and planets in the sidebar.");
        next.disabled = !page.truncated;
        next.onclick = () => void load(index + 1);
      } catch (error) {
        if (!reader.current()) return;
        count.textContent = t("读取失败", "Could not load");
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
