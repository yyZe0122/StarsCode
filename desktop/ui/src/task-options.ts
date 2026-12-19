import { t } from "./i18n";
import { createProfileReader, editRole, layers, profileProblem } from "./profiles";
import type { createProfilePicker } from "./profile-picker";
import type { ThreadSession } from "./session";
import { element, overrideProblem, type Draft } from "./turn";

export function createTaskOptions(session: ThreadSession, owner: () => Draft, edited: () => void,
  roles: ReturnType<typeof createProfilePicker>, roleField: HTMLElement) {
  const role = element("button", t("角色 ▾", "Role ▾"), "quiet");
  const agents = element("button", t("子代理 ▾", "Subagents ▾"), "quiet");
  function menu(button: HTMLButtonElement) {
    const box = element("section", "", "task-options");
    box.popover = "auto";
    box.setAttribute("aria-label", button.textContent!);
    button.popoverTargetElement = box;
    return box;
  }
  const stars = menu(role);
  const planets = menu(agents);
  // Share the same role picker and pending registration with Advanced.
  stars.onbeforetoggle = event => {
    if (event.newState === "open") stars.prepend(roleField);
  };
  const create = element("button", t("新建恒星", "New star"), "quiet");
  const edit = element("button", t("编辑角色", "Edit role"), "quiet");
  const row = element("div", "", "line");
  row.append(roles.trigger, roles.clear, create, edit);
  const prompt = element("textarea");
  prompt.rows = 4;
  prompt.autocomplete = "off";
  const model = element("input");
  model.placeholder = "provider/model";
  model.spellcheck = false;
  model.autocomplete = "off";
  const warning = element("p", "", "feedback");
  const error = element("p", "", "feedback");
  function override(title: string, field: HTMLInputElement | HTMLTextAreaElement, key: "subagent_model" | "system_prompt") {
    const label = element("label", title);
    const clear = element("button", t("清空", "Clear"), "quiet");
    clear.onclick = () => {
      field.value = "";
      field.dispatchEvent(new Event("input"));
      field.focus();
    };
    field.oninput = () => {
      if (field.value) owner()[key] = field.value;
      else delete owner()[key];
      edited();
    };
    label.append(field);
    return [label, clear];
  }
  const scope = element("p", t("仅当前任务临时覆盖，不改写共享角色库。清空可恢复默认。最多 128 KiB。",
    "Temporary override for this task only. Shared roles stay unchanged. Clear to inherit the default. Limit 128 KiB."), "hint");
  stars.append(row, ...override(t("本次任务临时提示词", "Temporary system prompt"), prompt, "system_prompt"), scope, warning);
  create.onclick = () => {
    stars.hidePopover();
    editRole(session, "star", "global", role, undefined, roles.open);
  };
  edit.onclick = () => {
    const profile = owner().profile!;
    stars.hidePopover();
    editRole(session, "star", profile.ref.scope, role, profile.ref, roles.open);
  };
  const defaults = element("button", t("设置共享默认子任务与网页模型 →", "Shared subtask and web defaults →"), "quiet");
  const bindings = document.querySelector<HTMLButtonElement>("#settings-edit-bindings")!;
  defaults.onclick = () => {
    planets.hidePopover();
    bindings.click();
  };
  const list = element("ul");
  planets.append(...override(t("本次任务临时子模型", "Temporary subagent model"), model, "subagent_model"),
    element("p", t("仅临时覆盖本次任务，共享用途绑定不变。", "Only this task is affected. Shared model bindings stay unchanged."), "hint"),
    error, defaults, element("h3", t("可用行星助手", "Available planets")), list);
  let request = 0;
  planets.onbeforetoggle = event => {
    const token = ++request;
    if (event.newState === "closed") return;
    defaults.disabled = bindings.disabled;
    defaults.title = defaults.disabled ? t("请先连接支持配置管理的 Core 并核实配置。", "Connect with configuration access and check settings first.") : "";
    const draft = owner();
    const reader = createProfileReader(session, () => token === request && owner() === draft);
    list.replaceChildren(element("li", t("正在读取…", "Loading…")));
    async function load() {
      const rows: HTMLElement[] = [];
      let cursor: string | undefined;
      do {
        const page = await reader.list(undefined, cursor);
        if (!reader.current()) return;
        for (const row of page.profiles) if (row.kind === "planet" && row.state === "active") {
          rows.push(element("li", [row.display_name, layers[row.scope], row.profile_id].join(" · ")));
        }
        cursor = page.truncated ? page.next_after_id : undefined;
      } while (cursor);
      list.replaceChildren(...(rows.length ? rows : [element("li", t("暂无启用的行星。", "No active planets."))]));
    }
    void load().catch(reason => { if (token === request) list.textContent = profileProblem(reason); });
  };
  function close() {
    for (const box of [stars, planets]) if (box.matches(":popover-open")) box.hidePopover();
  }
  function update(locked: boolean) {
    const draft = owner();
    role.disabled = agents.disabled = locked;
    if (locked) close();
    if (prompt.value !== (draft.system_prompt ?? "")) prompt.value = draft.system_prompt ?? "";
    if (model.value !== (draft.subagent_model ?? "")) model.value = draft.subagent_model ?? "";
    role.classList.toggle("staged", !!draft.system_prompt || !!draft.profile || !!draft.edits.role);
    agents.classList.toggle("staged", !!draft.subagent_model);
    create.hidden = !!session.selectedTree || !session.allows("profile_save");
    edit.hidden = create.hidden || !draft.profile;
    if (planets.matches(":popover-open")) defaults.disabled = bindings.disabled;
    warning.textContent = error.textContent = overrideProblem(draft);
    warning.hidden = error.hidden = !warning.textContent;
  }
  return { role, agents, stars, planets, update, close };
}
