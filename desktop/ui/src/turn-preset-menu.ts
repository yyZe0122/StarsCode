import { t } from "./i18n";
import { layers } from "./profiles";
import type { RoleDraft } from "./role-choice";
import type { ThreadSession } from "./session";
import { element, type Draft } from "./turn";
import { capturePreset, checkPreset, type CheckedPreset } from "./turn-preset-check";
import { openTurnPresets, projectKeys, type TurnPreset } from "./turn-presets";

interface PresetActions {
  owner(): Draft & RoleDraft;
  available(): boolean;
  version(): number;
  profiled(): boolean;
  takingOver(): boolean;
  apply(preset: TurnPreset, checked: CheckedPreset): void;
  failed(message: string): void;
}

function describe({ main, effort, child, role, star }: TurnPreset) {
  const inherit = t("继承", "Inherit");
  const model = main ? main.driver + " · " + main.model : star ? t("沿用恒星选模", "Follow star routing") : inherit;
  const actor = star ? [layers[star.ref.scope], star.ref.profile_id, star.ref.revision].join(" · ") : role ?? inherit;
  return [t("主模型", "Main model") + " · " + model, t("强度", "Effort") + " · " + (effort ?? inherit),
    t("临时子任务模型", "Temporary subtask model") + " · " + (child?.model ?? inherit),
    t("恒星或职责", "Star or role") + " · " + actor].join("\n");
}

export function createTurnPresetMenu(session: ThreadSession, actions: PresetActions) {
  const root = element("details", "", "turn-presets");
  const title = element("summary");
  const fields = element("fieldset");
  const button = (text: string) => element("button", text, "quiet");
  const select = element("select");
  select.setAttribute("aria-label", t("常用组合", "Saved presets"));
  const summary = element("p", "", "preset-selection");
  const use = button(t("切换到此组合", "Apply preset"));
  const set = button(t("设为项目默认", "Set project default"));
  const unset = button(t("清除项目默认", "Clear project default"));
  const create = button(t("用本轮选择新建", "New from this turn"));
  const copy = button(t("复制", "Duplicate"));
  const edit = button(t("编辑", "Edit"));
  const remove = button(t("删除", "Delete"));
  const controls = element("div", "", "line");
  controls.append(use, set, unset, create, copy, edit, remove);
  const form = element("div", "", "preset-form");
  const label = element("label", t("组合名称", "Preset name"));
  const name = element("input");
  name.autocomplete = "off";
  label.append(name);
  const source = element("select");
  source.setAttribute("aria-label", t("组合内容", "Preset choices"));
  source.append(new Option(t("保留已存选择", "Keep saved choices"), "saved"),
    new Option(t("改用本轮选择", "Replace with this turn’s choices"), "draft"));
  const confirm = button("");
  const cancel = button(t("取消", "Cancel"));
  const buttons = element("div", "", "line");
  buttons.append(confirm, cancel);
  form.append(label, source, buttons);
  const status = element("p", "", "preset-status");
  const storage = element("p", "", "feedback");
  status.setAttribute("role", "status");
  storage.setAttribute("role", "status");
  fields.append(select, summary, controls, form, status, storage, element("p",
    t("先选好模型、强度、临时子任务模型和恒星或职责，再新建或编辑。切换会替换本轮选择，继承项沿用原绑定。项目默认仅预填新空白对话。",
      "Choose a model, effort, temporary subtask model and star or role before saving. Applying replaces this turn’s choices. Inherited fields use the original binding. Project defaults only fill new blank chats."), "hint"));
  root.append(title, fields);

  let store: ReturnType<typeof openTurnPresets> | undefined;
  let owner: Draft | undefined;
  let project = "";
  let checking: (() => boolean) | undefined;
  const seen = new WeakSet<Draft>();

  function notify(message = "", problem = false) {
    status.classList.toggle("feedback", problem);
    status.textContent = message;
    status.hidden = !message;
  }

  function render(id = select.value) {
    const { items, warning } = store!;
    const preset = store!.project(projectKeys(session));
    const selected = items.get(id) ?? preset ?? items.values().next().value;
    title.textContent = [t("常用组合", "Saved presets"), preset && t("项目默认 · ", "Project default · ") + preset.name,
      warning && t("仅本窗口", "This window only")].filter(Boolean).join(" · ");
    select.replaceChildren(...Array.from(items.values(), item => new Option(item.name, item.id)));
    select.hidden = summary.hidden = !selected;
    select.value = selected?.id ?? "";
    summary.textContent = selected ? describe(selected) : "";
    use.hidden = edit.hidden = copy.hidden = remove.hidden = !selected;
    set.hidden = !selected || selected === preset;
    unset.hidden = !preset;
    storage.hidden = !warning;
    storage.textContent = warning;
    controls.hidden = false;
    form.hidden = true;
    select.disabled = false;
    name.value = "";
    notify();
  }

  function available() {
    const { connection } = session;
    return owner === actions.owner() && !root.hidden && !fields.disabled && actions.available()
      && connection.status === "connected" && connection.negotiated.mode === "persistent";
  }

  // Scope every awaited read to one opening and one revision. A → B → A,
  // a manual choice, or changing the project default all retire old work.
  function begin() {
    const { connection, workspace, selectedTree, root: view, generation } = session;
    if (connection.status !== "connected" || !available()) return;
    const { negotiated: ack } = connection;
    const instance = ack.instance_id;
    const draft = actions.owner();
    const { revision, profile, attachment, roleRegistration } = draft;
    const version = actions.version();
    const current = (): boolean => checking === current && available() && actions.owner() === draft
      && actions.version() === version && session.generation === generation && connection === session.connection
      && connection.negotiated === ack && ack.instance_id === instance && workspace === session.workspace && selectedTree === session.selectedTree
      && projectKeys(session)[0] === project && view === session.root && draft.revision === revision
      && draft.profile === profile && draft.attachment === attachment && draft.roleRegistration === roleRegistration;
    checking = current;
    function finish() {
      if (checking !== current) return false;
      const valid = current();
      checking = undefined;
      if (!valid) notify();
      return valid;
    }
    return { ack, current, draft, finish };
  }

  async function apply(preset: TurnPreset, automatic: boolean) {
    const request = begin();
    if (!request) return;
    const { ack, current, draft } = request;
    notify(t("正在核对组合…", "Checking preset…"));
    const checked = await checkPreset(session, preset, draft, ack, actions.profiled(), current, actions.takingOver());
    if (!request.finish()) return;
    if (typeof checked === "string") {
      const message = preset.name + " · " + checked + t(" 原稿未变，请重选或清除本轮选择。",
        " Draft unchanged. Reselect or clear this turn’s choices.");
      notify(message, true);
      if (automatic) actions.failed(message);
      return;
    }
    notify(t("已套用 · ", "Applied · ") + preset.name);
    actions.apply(preset, checked);
  }

  function changeDefault(item?: TurnPreset) {
    if (!available()) return;
    checking = undefined;
    seen.add(actions.owner());
    const error = store!.setDefault(projectKeys(session), item);
    render();
    if (error) notify(error, true);
  }
  select.onchange = () => {
    if (!available()) return;
    checking = undefined;
    render();
  };
  use.onclick = () => { if (available()) void apply(store!.items.get(select.value)!, false); };
  set.onclick = () => { if (available()) changeDefault(store!.items.get(select.value)); };
  unset.onclick = () => changeDefault();

  function open(mode: "new" | "copy" | "edit" | "delete") {
    if (!available()) return;
    checking = undefined;
    seen.add(actions.owner());
    const item = store!.items.get(select.value);
    const deleting = mode === "delete";
    controls.hidden = select.disabled = true;
    form.hidden = false;
    label.hidden = deleting;
    name.value = mode === "new" ? "" : item!.name + (mode === "copy" ? t(" 副本", " copy") : "");
    source.hidden = mode !== "edit";
    source.value = mode === "new" ? "draft" : "saved";
    summary.hidden = mode === "new";
    name.oninput = source.onchange = () => {
      checking = undefined;
      summary.hidden = source.value === "draft";
      notify();
    };
    confirm.textContent = deleting ? t("确认删除", "Confirm delete") : t("保存组合", "Save preset");
    notify(deleting ? t("同时解除各项目的默认关联。已应用的草稿保持不变。",
      "This clears the preset from all project defaults. Existing drafts stay unchanged.") : "");
    (deleting ? cancel : name).focus();
    confirm.onclick = async event => {
      if (event.detail > 1 || form.hidden || !available() || checking) return;
      if (deleting) {
        store!.remove(item!.id);
        render();
        (select.hidden ? create : select).focus();
        return;
      }
      const id = mode === "edit" ? item!.id : crypto.randomUUID();
      const requestedName = name.value.trim();
      const request = begin();
      if (!request) return;
      notify(t("正在核对组合…", "Checking preset…"));
      const choices = source.value === "saved" ? item!
        : await capturePreset(session, request.draft, request.ack, request.current);
      if (!request.finish()) return;
      const error = typeof choices === "string" ? choices : store!.save({ ...choices, id, name: requestedName });
      if (error) return notify(error, true);
      render(id);
      select.focus();
    };
  }
  create.onclick = () => open("new");
  copy.onclick = () => open("copy");
  edit.onclick = () => open("edit");
  remove.onclick = () => open("delete");
  cancel.onclick = () => {
    if (!available()) return;
    checking = undefined;
    render();
    (select.hidden ? create : select).focus();
  };

  function update(locked: boolean) {
    const { connection, workspace, selectedTree } = session;
    root.hidden = connection.status !== "connected" || connection.negotiated.mode !== "persistent";
    fields.disabled = locked || session.loading || !!selectedTree && !session.caughtUp;
    if (root.hidden) {
      if (owner) {
        select.replaceChildren();
        title.textContent = summary.textContent = storage.textContent = name.value = "";
        notify();
      }
      owner = checking = undefined;
      root.open = false;
      return;
    }
    const draft = actions.owner();
    const keys = projectKeys(session);
    if (owner !== draft || project !== keys[0]) {
      owner = draft;
      project = keys[0];
      checking = undefined;
      store ??= openTurnPresets();
      render("");
    } else if (checking && !checking()) {
      checking = undefined;
      notify();
    }
    if (seen.has(draft) || !workspace || selectedTree || !available()) return;
    if (!session.workspaceProject?.project_id && (session.sessions?.busy || session.projects?.busy)) return;
    seen.add(draft);
    if (draft.revision || draft.sent || draft.profile || draft.effort || draft.system_prompt || draft.subagent_model || draft.roleRegistration
      || draft.attachment || Object.keys(draft.edits).length) return;
    const preset = store!.project(keys);
    if (preset) void apply(preset, true);
  }

  return { root, update, get checking() { return !!checking; }, cancel() { checking = undefined; notify(); } };
}
