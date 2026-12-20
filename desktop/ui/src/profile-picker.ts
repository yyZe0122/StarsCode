import { t, locale } from "./i18n";
import { iconButton } from "./star-icons";
import { bindContextMenu, controlItem, copyItem } from "./context-menu";
import { compareBusinessIds } from "./business-id";
import { failureCapsule, failureOf } from "./failure";
import { createProfileReader, layers, profileDescription, profileProblem, profileReport, sameProfile, type WatchProfile } from "./profiles";
import { profileUsesAntigravity } from "./profile-types";
import type { ThreadSession } from "./session";
import { antigravityProblem, automaticStarHint, choices, currentProfile, element, profileAck, type Draft, type ProfileChoice } from "./turn";
import type { Negotiated, ProfileRef, ProfileSummary } from "./types";
import "./profile-picker.css";

type Preflight = Awaited<ReturnType<ReturnType<typeof createProfileReader>["preflight"]>>;

// A saved reference and a manual pick must pass the same effective-version
// check. The example returned for an automatic star is never a model override.
export function starChoice({ ref, profile, result, canSelect }: Preflight, ack: Negotiated, workspace: string): ProfileChoice | string {
  const basis = result.basis === "running" ? t("运行快照", "Running snapshot") : t("配置预览", "Configuration preview");
  if (!canSelect() || result.state !== "allowed") {
    const state = result.state === "conditional" ? t("有条件", "Conditional") : t("不可选", "Unavailable");
    return t(`${basis} · ${state}。仅可选用预检允许、继承工作目录的恒星。`,
      `${basis} · ${state}. Only stars that pass preflight and inherit the working directory are eligible.`)
      + (result.state === "blocked" ? " · " + result.reason : "");
  }
  const { model, driver, effective_mode } = result.selection;
  const problem = (driver === "antigravity" || profileUsesAntigravity(profile)) && antigravityProblem(ack);
  if (problem) return problem;
  const automatic = profile.binding.slot === "default";
  const candidate = !automatic && [profile.binding, ...(profile.fallbacks ?? [])]
    .find(b => b.driver === driver && b.model === model);
  const label = [layers[ref.scope], ref.profile_id, effective_mode, basis, automatic ? t("自动选择", "Automatic") : model].join(" · ");
  return {
    ref, label, automatic, effectiveMode: effective_mode, permission: result.selection.effective_permission,
    driver, model, ack, workspace, inputs: profile.input_modalities,
    ...(candidate && candidate.effort && { effort: candidate.effort }),
  };
}

export function createProfilePicker(session: ThreadSession, panel: HTMLElement, currentDraft: () => Draft,
  changed: () => void, watchProfile: WatchProfile, returnTo: HTMLElement) {
  const trigger = element("button", "", "quiet profile-trigger");
  trigger.setAttribute("aria-haspopup", "dialog");
  const clear = element("button", t("清除恒星", "Clear star"), "quiet profile-clear");
  const recent = new Map<string, ProfileSummary[]>();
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
    const text = stale ? t("重选恒星", "Reselect star") : t("选择共享恒星", "Choose shared star");
    if (trigger.textContent !== text) trigger.textContent = text;
    trigger.title = profile ? t("选择恒星，或在输入区临时指定主模型。", "Choose a star or override the model in the composer.")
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

  function open(saved?: ProfileRef) {
    const { workspace, generation, connection } = session;
    const negotiated = profileAck(session);
    const draft = currentDraft();
    const selected = draft.profile;
    if (!negotiated || active || trigger.hidden || trigger.disabled) return;
    const ack = negotiated;
    const { revision, effort } = draft;
    const edits = { ...draft.edits };
    const replacing = !!edits.role;
    const key = JSON.stringify([ack.instance_id, workspace]);

    const dialog = element("dialog", "", "profile-picker");
    dialog.setAttribute("aria-label", t("选择新对话恒星", "Choose a star for a new conversation"));
    const header = element("header");
    const path = element("span", workspace);
    path.title = workspace;
    const close = iconButton(element("button", "", "quiet"), "close", t("关闭", "Close"));
    header.append(element("h2", t("选择恒星", "Choose star")), path, close);
    const directory = element("section", "", "role-directory");
    const search = element("input");
    search.type = "search";
    search.placeholder = t("筛选本页名称或 ID", "Filter this page by name or ID");
    search.setAttribute("aria-label", search.placeholder);
    search.autocomplete = "off";
    search.autofocus = true;
    const nav = element("nav");
    const count = element("span");
    count.setAttribute("role", "status");
    const refresh = iconButton(element("button", "", "quiet"), "refresh", t("刷新恒星目录", "Refresh star catalog"));
    nav.append(count, refresh);
    const list = element("ul");
    const pages = element("nav");
    const prev = element("button", t("上一页", "Previous"), "quiet");
    const next = element("button", t("下一页", "Next"), "quiet");
    pages.append(prev, next);
    directory.append(search, nav, list, pages);
    const detail = element("section", "", "role-detail");
    detail.tabIndex = 0;
    detail.setAttribute("aria-label", t("恒星详情与预检", "Star details and preflight"));
    const footer = element("footer");
    const status = element("span");
    status.setAttribute("role", "status");
    const back = element("button", t("返回列表", "Back to list"), "quiet role-back");
    const choose = element("button", replacing ? t("替换当前选择并选用", "Replace selection and use star")
      : t("选用此恒星", "Use this star"), "primary");
    footer.append(back, status, choose);
    dialog.append(header, directory, detail, footer);
    panel.append(dialog);

    const valid = () => dialog.open && connection === session.connection && ack === profileAck(session)
      && workspace === session.workspace && generation === session.generation && !session.selectedTree
      && draft === currentDraft() && draft.profile === selected && !draft.sending && draft.unresolvedAt === undefined
      && revision === draft.revision && effort === draft.effort && choices.every(key => edits[key] === draft.edits[key]);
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

    async function inspect(row: ProfileRef, button?: HTMLButtonElement) {
      if (!valid() || button && !list.contains(button)) return;
      const reader = begin();
      list.querySelector("[aria-current]")?.removeAttribute("aria-current");
      button?.setAttribute("aria-current", "true");
      dialog.classList.add("inspecting");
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
        const choice = starChoice(checked, ack, workspace);
        if (typeof choice === "string") {
          status.textContent = choice;
          return;
        }
        status.textContent = (locale === "zh-CN"
          ? `${basis} · 预检允许。请核对来源、提示词和权限。选用只修改草稿，发送时再次核准。`
          : `${basis} · Preflight passed. Check the source, prompt and permissions. Selecting a star only updates the draft. Core checks again when you send.`);
        if (choice.automatic) status.textContent += " " + automaticStarHint;
        choose.disabled = false;
        choose.onclick = event => {
          if (event.detail > 1 || !canSelect()) return;
          dismiss();
          delete draft.edits.role;
          draft.profile = choice;
          const item = { ...ref, display_name: profile.display_name, kind: profile.kind, state: profile.state };
          recent.set(key, [item, ...(recent.get(key) ?? []).filter(entry => entry.profile_id !== ref.profile_id)].slice(0, 8));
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

    function entry(row: ProfileSummary, recent = false) {
      const item = element("li");
      const button = element("button", "", "quiet");
      const shadows = row.shadows?.map(scope => layers[scope]).join(t("、", ", "));
      const source = [layers[row.scope], recent ? t("最近选用", "Recently selected") : t("已启用", "Active"), shadows && t("遮蔽", "Overrides ") + shadows,
        selected && sameProfile(selected.ref, row) && t("已暂存", "Selected in draft")].filter(Boolean).join(" · ");
      button.append(element("strong", row.display_name), element("code", row.profile_id), element("span", source),
        element("code", row.revision.slice(0, 12)));
      button.onclick = () => void inspect(row, button);
      bindContextMenu(item, () => ({ current: valid, items: [controlItem(button, t("查看角色详情", "View role details")),
        copyItem(t("复制角色 ID", "Copy role ID"), row.profile_id)] }));
      item.append(button);
      return item;
    }

    function browse() {
      dialog.classList.remove("inspecting");
      choose.disabled = true;
      choose.onclick = null;
      detail.textContent = t("选择恒星，查看详情和预检结果。同名模板按项目、工作区、全局的顺序生效。",
        "Choose a star to see details and preflight results. For matching IDs, Project takes precedence over Workspace, then Global.");
      status.textContent = t("项目恒星可能来自仓库，请核对初始提示词和权限。",
        "Project stars may come from the repository. Check the initial prompt and permissions.");
    }

    async function load(index: number, preview?: ProfileRef) {
      if (!valid()) return;
      const reader = begin();
      browse();
      search.focus();
      search.oninput = null;
      prev.disabled = next.disabled = true;
      list.replaceChildren();
      list.scrollTop = 0;
      count.textContent = t("正在读取…", "Loading…");
      const after = cursors[index];
      try {
        const page = await reader.list(undefined, after);
        if (!reader.current()) return;
        cursors.length = index + 1;
        if (page.truncated) cursors.push(page.next_after_id);
        // A page only verifies its own ID range. Other recent entries still
        // require a fresh effective lookup and preflight before selection.
        const used = (recent.get(key) ?? []).filter(item =>
          compareBusinessIds(item.profile_id, after ?? "") <= 0
          || page.truncated && compareBusinessIds(item.profile_id, page.next_after_id) > 0
          || page.profiles.some(row => sameProfile(row, item)));
        recent.set(key, used);
        function filter() {
          ++epoch;
          browse();
          const query = search.value.trim().toLowerCase();
          const matches = (row: ProfileSummary) => row.display_name.toLowerCase().includes(query) || row.profile_id.toLowerCase().includes(query);
          const found = page.profiles.filter(item => item.kind !== "planet" && matches(item));
          const latest = used.filter(matches);
          count.textContent = t(`第 ${index + 1} 页 · ${found.length} 项`, `Page ${index + 1} · ${found.length} items`);
          list.replaceChildren();
          if (latest.length) {
            list.append(element("li", t("本窗口最近使用", "Recent in this window"), "role-group"), ...latest.map(row => entry(row, true)),
              element("li", t("本页恒星", "This page"), "role-group"));
          }
          list.append(...found.map(row => entry(row)));
          if (!found.length) list.append(element("li", t("本页无匹配项", "No matches on this page"), "role-group"));
          list.scrollTop = 0;
        }
        search.oninput = filter;
        filter();
        if (!page.profiles.length) detail.textContent = t("本页没有有效模板。可在“群星 → 星球角色”中管理各层模板。",
          "No active templates on this page. Manage templates by scope under Stars → Roles.");
        next.disabled = !page.truncated;
        next.onclick = () => void load(index + 1);
        if (preview) void inspect(preview);
      } catch (error) {
        if (!reader.current()) return;
        count.textContent = t("读取失败", "Could not load");
        detail.replaceChildren(element("p", profileProblem(error), "feedback"));
        dialog.classList.add("inspecting");
      }
      prev.disabled = !index;
      prev.onclick = () => void load(index - 1);
    }

    list.onkeydown = event => {
      if (event.isComposing || !(event.target instanceof HTMLButtonElement)) return;
      const buttons = Array.from(list.querySelectorAll("button"));
      const index = buttons.indexOf(event.target);
      const to = event.key === "ArrowDown" ? buttons[index + 1] : event.key === "ArrowUp" ? buttons[index - 1]
        : event.key === "Home" ? buttons[0] : event.key === "End" ? buttons.at(-1) : null;
      if (!to) return;
      event.preventDefault();
      to.focus();
    };
    back.onclick = () => {
      ++epoch;
      browse();
      (list.querySelector<HTMLButtonElement>("[aria-current]") ?? search).focus();
    };
    close.onclick = () => {
      dismiss();
      trigger.focus({ preventScroll: true });
    };
    dialog.onkeydown = event => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229 || event.repeat) return;
      event.preventDefault();
      close.click();
    };
    dialog.oncancel = event => {
      event.preventDefault();
      close.click();
    };
    refresh.onclick = () => void load(0);
    active = { valid, dismiss };
    dialog.showModal();
    void load(0, saved);
  }

  return { trigger, clear, open, update };
}
