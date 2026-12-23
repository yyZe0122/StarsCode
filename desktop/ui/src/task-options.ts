import { t } from "./i18n";
import { createModelChoice } from "./model-choice";
import { supportsMethod } from "./protocol-helpers";
import { validWorkflowModel } from "./workflow-types";
import { createProfileReader, editRole, layers, profileProblem } from "./profiles";
import type { createProfilePicker } from "./profile-picker";
import type { ThreadSession } from "./session";
import { element, overrideProblem, type Draft } from "./turn";

export function createTaskOptions(session: ThreadSession, owner: () => Draft, edited: () => void,
  roles: ReturnType<typeof createProfilePicker>, panel: HTMLElement, trigger: HTMLButtonElement) {
  const stars = element("fieldset", "", "task-options");
  const temporary = element("fieldset", "", "task-options");
  const subtasks = element("fieldset", "", "task-options");
  const title = trigger.title;
  const create = element("button", t("新建恒星", "New star"), "quiet");
  const edit = element("button", t("编辑角色", "Edit role"), "quiet");
  const row = element("div", "", "line");
  row.append(roles.trigger, roles.clear, create, edit);
  stars.append(row);
  const prompt = element("textarea");
  prompt.rows = 8;
  prompt.autocomplete = "off";
  const model = element("input");
  model.placeholder = "provider/model";
  model.spellcheck = false;
  model.autocomplete = "off";
  const promptError = element("p", "", "feedback");
  const childError = element("p", "", "feedback");
  for (const error of [promptError, childError]) error.setAttribute("role", "status");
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
    field.id = "turn-" + key;
    label.htmlFor = field.id;
    const header = element("div", "", "line override-label");
    header.append(label, clear);
    return [header, field];
  }
  const scope = element("p", t("仅替换本轮角色提示词，保留全局和项目规则。清空恢复默认。",
    "Replaces the role prompt for this turn. Global and project rules still apply. Clear to restore the default."), "hint");
  temporary.append(...override(t("本轮提示词 · 最多 128 KiB", "Turn prompt · Up to 128 KiB"), prompt, "system_prompt"),
    scope, promptError);
  create.onclick = () => {
    panel.hidePopover();
    editRole(session, "star", "global", trigger, undefined, roles.open);
  };
  edit.onclick = () => {
    const profile = owner().profile!;
    panel.hidePopover();
    editRole(session, "star", profile.ref.scope, trigger, profile.ref, roles.open);
  };
  const planets = element("details");
  const list = element("ul");
  planets.append(element("summary", t("可用行星子代理", "Available planet subagents")), list);
  const catalog = element("div");
  let child: { current(): boolean; picker: ReturnType<typeof createModelChoice> } | undefined;
  function clearChild() {
    if (!child) return;
    child.picker.close();
    child.picker.root.remove();
    child = undefined;
  }
  function updateChild(open = panel.matches(":popover-open")) {
    const { connection, generation, workspace, selectedTree } = session;
    if (child && !child.current()) clearChild();
    catalog.hidden = connection.status !== "connected" || !supportsMethod(connection.negotiated, "config_catalog");
    if (!open || subtasks.hidden || child || catalog.hidden || connection.status !== "connected" || subtasks.disabled) return;
    const draft = owner();
    const { revision } = draft;
    const current = (): boolean => child?.current === current && connection === session.connection && generation === session.generation && workspace === session.workspace
      && session.selectedTree === selectedTree && !session.workflowTree && !session.deleteBlocked && !subtasks.disabled
      && supportsMethod(connection.negotiated, "config_catalog") && draft === owner() && revision === draft.revision;
    const picker = createModelChoice({
      ack: connection.negotiated, view: "running", effortMode: "inherit", discover: false,
      label: t("搜索临时子任务模型", "Find a temporary subtask model"), current,
      value: () => draft.subagent_model ? { model: draft.subagent_model } : {},
      filter: item => item.capabilities.child.state !== "blocked",
      allow: item => item.capabilities.child.state !== "blocked" && validWorkflowModel(item.model),
      describe: item => item.capabilities.child.state === "conditional" ? t("有条件", "Conditional") : "",
      onPick(selection) {
        if (!current()) return;
        model.value = selection.model;
        model.dispatchEvent(new Event("input"));
        model.focus();
      },
    });
    child = { current, picker };
    catalog.replaceChildren(picker.root);
  }
  subtasks.append(...override(t("临时子任务模型", "Temporary subtask model"), model, "subagent_model"),
    catalog, element("p", t("只用于本轮未指定模型的新子任务。清空后沿用默认分配。",
      "Applies to new subtasks without a fixed model this turn. Clear to use the defaults."), "hint"),
    childError, planets);
  let request = 0;
  panel.onbeforetoggle = event => {
    if (event.newState === "open") return updateChild(true);
    ++request;
    planets.open = false;
  };
  planets.ontoggle = () => {
    const token = ++request;
    if (!planets.open) return;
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
  function update(locked: boolean) {
    const draft = owner();
    stars.disabled = temporary.disabled = subtasks.disabled = locked;
    if (child || panel.matches(":popover-open")) updateChild();
    if (prompt.value !== (draft.system_prompt ?? "")) prompt.value = draft.system_prompt ?? "";
    if (model.value !== (draft.subagent_model ?? "")) model.value = draft.subagent_model ?? "";
    const staged = !!(draft.system_prompt || draft.subagent_model || draft.profile || draft.edits.role);
    trigger.classList.toggle("info-dot", staged);
    trigger.title = staged ? title + t(" · 已设置临时覆盖", " · Overrides active") : title;
    trigger.setAttribute("aria-label", trigger.title);
    create.hidden = !!session.selectedTree || !session.allows("profile_save");
    edit.hidden = create.hidden || !draft.profile;
    stars.hidden = !!session.selectedTree;
    promptError.textContent = overrideProblem({ system_prompt: prompt.value });
    childError.textContent = overrideProblem({ subagent_model: model.value });
    promptError.hidden = !promptError.textContent;
    childError.hidden = !childError.textContent;
  }
  return { stars, temporary, subtasks, update, updateChild, clearChild };
}
