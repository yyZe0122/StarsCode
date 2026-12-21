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
  const fields = element("fieldset", "", "task-options");
  const title = trigger.title;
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
  const error = element("p", "", "feedback");
  error.setAttribute("role", "status");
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
  fields.append(row, ...override(t("本次任务临时提示词", "Temporary system prompt"), prompt, "system_prompt"), scope);
  create.onclick = () => {
    panel.hidePopover();
    editRole(session, "star", "global", trigger, undefined, roles.open);
  };
  edit.onclick = () => {
    const profile = owner().profile!;
    panel.hidePopover();
    editRole(session, "star", profile.ref.scope, trigger, profile.ref, roles.open);
  };
  const defaults = element("button", t("设置共享默认子任务与网页模型 →", "Shared subtask and web defaults →"), "quiet");
  const bindings = document.querySelector<HTMLButtonElement>("#settings-edit-bindings")!;
  defaults.onclick = () => {
    panel.hidePopover();
    bindings.click();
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
    if (!open || child || catalog.hidden || connection.status !== "connected" || fields.disabled) return;
    const draft = owner();
    const { revision } = draft;
    const current = (): boolean => child?.current === current && connection === session.connection && generation === session.generation && workspace === session.workspace
      && session.selectedTree === selectedTree && !session.workflowTree && !session.deleteBlocked && !fields.disabled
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
  fields.append(...override(t("临时子任务模型", "Temporary subtask model"), model, "subagent_model"),
    catalog, element("p", t("可手填完整引用。只用于新建且未指定模型的子任务，清空后沿用共享设置。",
      "You can enter a full reference. This applies to new subtasks without a fixed model. Clear to inherit shared settings."), "hint"),
    error, defaults, planets);
  let request = 0;
  function updateDefaults() {
    defaults.disabled = bindings.disabled;
    defaults.title = defaults.disabled ? t("请先连接支持配置管理的 Core 并核实配置。", "Connect with configuration access and check settings first.") : "";
  }
  panel.onbeforetoggle = event => {
    if (event.newState === "open") {
      updateChild(true);
      return updateDefaults();
    }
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
    fields.disabled = locked;
    if (child || panel.matches(":popover-open")) updateChild();
    if (prompt.value !== (draft.system_prompt ?? "")) prompt.value = draft.system_prompt ?? "";
    if (model.value !== (draft.subagent_model ?? "")) model.value = draft.subagent_model ?? "";
    const staged = !!(draft.system_prompt || draft.subagent_model || draft.profile || draft.edits.role);
    trigger.classList.toggle("info-dot", staged);
    trigger.title = staged ? title + t(" · 已设置临时覆盖", " · Overrides active") : title;
    trigger.setAttribute("aria-label", trigger.title);
    create.hidden = !!session.selectedTree || !session.allows("profile_save");
    edit.hidden = create.hidden || !draft.profile;
    if (panel.matches(":popover-open")) updateDefaults();
    error.textContent = overrideProblem(draft);
    error.hidden = !error.textContent;
  }
  return { fields, update, clearChild };
}
