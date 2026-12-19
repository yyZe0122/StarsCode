import { setupBusinessIdInput, validBusinessId } from "./business-id";
import { createChoice } from "./choice";
import { editRole } from "./profiles";
import { t } from "./i18n";
import { input, label, select } from "./provider-editor";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type {
  ProfileRef, ProfileScope, WorkflowDiagnosticField, WorkflowNode, WorkflowNodeKind, WorkflowPort,
} from "./types";
import { resolveWorkflowLocation, type WorkflowLocation } from "./workflow-diagnostics";
import {
  terminalChoices, workflowReferences, type PortDirection, type PortTarget,
  type WorkflowDraft, type WorkflowDraftIssue,
} from "./workflow-draft";
import { createWorkflowModelPicker } from "./workflow-model-picker";
import { offerDeletionUndo } from "./workflow-edges";
import { attemptChoices, nextWorkflowId } from "./workflow-fields";
import "./workflow-node-editor.css";

const layers = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };
const kinds = { star: t("恒星", "Star"), planet: t("行星", "Planet"), human_gate: t("人工门", "Human gate") };
const directions = { inputs: t("输入", "Input"), outputs: t("输出", "Output") };
const modalities = { text: t("文本", "Text"), image: t("图片", "Image"), video: t("视频", "Video") };
const edgeKinds = { delegate: t("委派", "Delegation"), precedes: t("前置", "Prerequisite"), artifact: t("产物", "Artifact"), rework: t("返工", "Rework") };
type Fields = Partial<Record<WorkflowDiagnosticField, HTMLElement>>;

export interface WorkflowProfileRequest {
  scope: ProfileScope;
  node: WorkflowNode;
  trigger: HTMLButtonElement;
  current(): boolean;
  choose(ref: ProfileRef): boolean;
}

export interface WorkflowNodeEditorOptions {
  session: ThreadSession;
  // The owner checks the workspace, physical target and negotiated connection.
  current(): boolean;
  pickProfile?(request: WorkflowProfileRequest): void;
  onSelectNode?(node: WorkflowNode | undefined): void;
}

function button(text: string, click: () => void, style = "") {
  const control = element("button", text, style);
  control.type = "button";
  control.onclick = event => { if (event.detail <= 1) click(); };
  return control;
}

function row(...children: HTMLElement[]) {
  const group = element("div", "", "workflow-edit-row");
  group.append(...children);
  return group;
}

function group(title: string) {
  const section = element("details");
  section.append(element("summary", title));
  return section;
}

function identifier(value: string) {
  const field = input(value);
  field.required = true;
  setupBusinessIdInput(field);
  return field;
}

// An out-of-range value on a physical read stays visible until corrected.
function retries(value: number | undefined, inherit = false) {
  const field = element("select");
  if (inherit) field.add(new Option(t("沿用默认值", "Use default"), ""));
  for (let i = 0; i <= 8; i++) field.add(new Option(String(i), String(i)));
  if (value !== undefined && !(Number.isInteger(value) && value >= 0 && value <= 8)) {
    const invalid = new Option(String(value) + t("（超出范围）", " (out of range)"), String(value));
    invalid.disabled = true;
    field.add(invalid);
  }
  field.value = String(value ?? "");
  return field;
}

function updateOptions(field: HTMLSelectElement, labels: string[]) {
  if (field.length > labels.length) field.length = labels.length;
  labels.forEach((text, index) => {
    const option = field.options[index];
    if (!option) field.add(new Option(text, String(index)));
    else if (option.text !== text) option.text = text;
  });
}

export function createWorkflowNodeEditor(draft: WorkflowDraft, options: WorkflowNodeEditorOptions) {
  const { graph, changed } = draft;
  const fields = element("fieldset", "", "workflow-node-editor");
  const heading = element("legend");
  const issue = button("", () => {
    const problem = draft.check();
    if (problem) show(problem);
  });
  issue.className = "quiet workflow-edit-issue";
  fields.append(heading, issue);
  const shared = element("p",
    t("项目群星系统可随 Git 分享，请勿填写凭据或宿主配置。覆盖同名活动图只能改显示名、布局或降低预算。",
      "Project workflows can be shared via Git. Omit credentials and host settings. When overriding an active workflow with the same ID, you may only change its display name or layout, or lower its limits."), "workflow-edit-note");
  shared.setAttribute("role", "status");

  const header = group(t("模板信息", "Template details"));
  const budget = group(t("尝试与返工上限", "Attempt and rework limits"));
  header.open = draft.creating;
  const id = identifier(graph.workflow_id);
  id.readOnly = !draft.creating;
  let followName = draft.creating;
  id.oninput = () => { followName = false; graph.workflow_id = id.value; changed(); };
  const name = element("textarea");
  name.rows = 1;
  name.autocomplete = "off";
  name.spellcheck = false;
  name.required = true;
  const originalName = graph.display_name;
  name.value = originalName;
  const shownName = name.value;
  name.oninput = () => {
    // Textareas normalize CRLF even when the original name is unchanged.
    graph.display_name = name.value === shownName ? originalName : name.value;
    if (followName) graph.workflow_id = id.value = validBusinessId(name.value) ? name.value : "";
    changed();
  };
  const limits = graph.limits;
  const defaults = retries(limits.default_node_retries);
  const reworks = retries(limits.max_reworks_per_edge);
  const total = input(String(limits.max_total_attempts));
  total.required = true;
  defaults.oninput = () => { limits.default_node_retries = Number(defaults.value); changed(); };
  reworks.oninput = () => { limits.max_reworks_per_edge = Number(reworks.value); changed(); };
  total.oninput = () => { limits.max_total_attempts = total.valueAsNumber; changed(); };
  header.append(row(label(t("显示名", "Display name"), name),
    label(id.readOnly ? t("群星系统 ID · 只读", "Workflow ID · read-only") : t("群星系统 ID · 默认同名", "Workflow ID · defaults to name"), id)));
  budget.append(
    row(label(t("默认重试", "Default retries"), defaults), label(t("单边返工上限", "Rework limit per edge"), reworks), label(t("总尝试上限", "Total attempt limit"), total)),
    attemptChoices(total, 1),
    element("p", t("总尝试为 1–1024，至少覆盖恒星一次、各终点及其前置中的每颗行星各一次。",
      "Set 1–1,024 attempts. Allow at least one for the star and one for each planet that is a terminal or a prerequisite of a terminal.")));

  const terminalGroup = group(t("终点", "Terminal"));
  const terminals = element("select");
  terminals.size = 3;
  const removeTerminal = button(t("移除所选终点", "Remove selected terminal"), () => {
    const index = terminals.selectedIndex;
    if (index < 0 || !available()) return;
    const [terminal] = graph.terminal_ids.splice(index, 1);
    changed();
    offerDeletionUndo(draft, fields, available, t("已移除终点 · ", "Terminal removed · ") + terminal,
      () => graph.terminal_ids.splice(index, 0, terminal));
    (terminals.length ? terminals : terminalGroup.querySelector("summary")!).focus();
  }, "danger-outline");
  terminalGroup.append(label(t("已指定的终点", "Selected terminals"), terminals), removeTerminal,
    element("p", t("在节点属性中指定终点。终点不能是恒星，也不能再引出前置或产物连线。",
      "Set terminals in Node properties. A terminal cannot be a star or have outgoing prerequisite or artifact edges.")));
  const picker = element("select");
  const addStar = button(t("添加恒星", "Add star"), () => addNode("star"));
  const addPlanet = button(t("添加行星", "Add planet"), () => addNode("planet"));
  const addGate = button(t("添加人工门", "Add human gate"), () => addNode("human_gate"));
  const properties = element("div", "", "workflow-edit-properties");
  const nodes = element("div", "", "workflow-edit-actions");
  nodes.append(addStar, addPlanet, addGate);
  fields.append(header);
  if (draft.creating && options.session.workspace) {
    const advanced = group(t("高级选项", "Advanced options"));
    const scope = select(layers);
    scope.value = draft.scope;
    scope.onchange = () => {
      if (available()) draft.setScope(scope.value as ProfileScope);
      scope.value = draft.scope;
    };
    advanced.append(label(t("保存范围", "Save in"), scope),
      element("p", t("切换范围将保留草稿，重新核对已绑定的角色。", "Changing scope keeps the draft and rechecks bound roles.")));
    fields.append(advanced);
  }
  fields.append(shared, budget, terminalGroup, nodes, label(t("编辑节点", "Edit node"), picker), properties);
  const graphFields: Fields = {
    workflow: name, workflow_id: id, display_name: name, schema_version: heading, state: heading, nodes: picker,
    terminal_ids: terminals, limits: defaults, default_node_retries: defaults, max_reworks_per_edge: reworks,
    max_total_attempts: total,
  };
  let selected: WorkflowNode | undefined = graph.nodes[0];
  let modelPicker: ReturnType<typeof createWorkflowModelPicker> | undefined;
  let nodeFields: Fields = {};
  const portFields = new Map<WorkflowPort, Fields>();
  let closed = false;
  let selection = 0;
  let confirmation: HTMLDialogElement | undefined;
  const available = () => !closed && fields.isConnected && !fields.disabled && options.current();

  function confirm(title: string, lines: string[], apply: () => void) {
    if (confirmation || !available()) return;
    const version = draft.generation();
    const dialog = element("dialog", "", "workflow-edit-confirm");
    dialog.setAttribute("aria-label", title);
    const list = element("ul");
    list.tabIndex = 0;
    for (const text of lines) list.append(element("li", text));
    const cancel = button(t("取消", "Cancel"), dismiss);
    const accept = button(t("确认移除", "Confirm removal"), () => {
      if (confirmation !== dialog || !dialog.open || !draft.current(version) || !available()) return;
      dismiss();
      apply();
    }, "danger");
    dialog.append(element("h3", title), list, row(cancel, accept));
    dialog.oncancel = event => { event.preventDefault(); dismiss(); };
    confirmation = dialog;
    fields.closest("dialog")!.append(dialog);
    cancel.autofocus = true;
    dialog.showModal();
  }

  function dismiss() {
    confirmation?.close();
    confirmation?.remove();
    confirmation = undefined;
  }

  function remove(node: WorkflowNode, target?: PortTarget) {
    if (!available() || selected !== node) return;
    const links = workflowReferences(graph, node, target);
    const index = graph.nodes.indexOf(node);
    const title = t("节点 #", "Node #") + (index + 1) + " · " + (node.node_id || t("未命名", "Untitled"))
      + (target ? t(" 的", " · ") + directions[target.direction] + t("端口 #", " port #") + (node[target.direction]!.indexOf(target.port) + 1)
        + " · " + (target.port.port_id || t("未命名", "Untitled")) : "");
    const lines = links.edges.map(edge => {
      const from = edge.from + (edge.output_port === undefined ? "" : "." + edge.output_port);
      const to = edge.to + (edge.input_port === undefined ? "" : "." + edge.input_port);
      return t("连线 #", "Edge #") + (graph.edges.indexOf(edge) + 1) + " · " + edgeKinds[edge.kind] + " " + edge.edge_id + " · " + from + " → " + to;
    });
    for (const i of links.terminals) lines.push(t("终点 #", "Terminal #") + (i + 1) + " · " + graph.terminal_ids[i]);
    if (!target && !lines.length) {
      apply();
      offerDeletionUndo(draft, fields, available, t("已移除", "Removed ") + title, () => {
        graph.nodes.splice(index, 0, node);
        selected = node;
        renderNode();
        options.onSelectNode?.(node);
      });
      return;
    }
    if (!lines.length) lines.push(t("没有关联连线或终点。", "No connected edges or terminals."));
    else lines.unshift(links.ambiguous ? t("存在同名项，以下引用归属不明，将全部保留。",
      "Duplicate IDs make these references ambiguous. All references below will be kept.") : t("以下关联项也将一并移除。", "These related items will also be removed."));
    confirm(t("移除", "Remove ") + title + t("？", "?"), lines, apply);
    function apply() {
      links.remove();
      if (!target) selected = graph.nodes[Math.min(index, graph.nodes.length - 1)];
      renderNode();
      changed();
      if (!target) options.onSelectNode?.(selected);
      focus(target ? nodeFields[target.direction] ?? nodeFields.node_id! : selected ? picker : addStar);
    }
  }

  function idControl(node: WorkflowNode, target?: PortTarget) {
    const field = identifier(target ? target.port.port_id : node.node_id);
    let links: ReturnType<typeof workflowReferences> | undefined;
    field.oninput = () => {
      links ??= workflowReferences(graph, node, target);
      links.rename(field.value);
      changed();
    };
    field.onblur = () => { links = undefined; };
    return field;
  }

  function portTypes(node: WorkflowNode, direction: PortDirection) {
    const pairs = new Map<string, WorkflowPort>();
    const opposite = direction === "inputs" ? "outputs" : "inputs";
    // Suggest a compatible endpoint on another node first.
    for (const side of [opposite, direction] as const) {
      for (const owner of graph.nodes) {
        if (owner === node && side === opposite) continue;
        for (const p of owner[side] ?? []) {
          if (validBusinessId(p.type_id)) pairs.set(JSON.stringify([p.type_id, p.modality]), p);
        }
      }
    }
    for (const p of node[opposite] ?? []) {
      if (validBusinessId(p.type_id)) pairs.set(JSON.stringify([p.type_id, p.modality]), p);
    }
    return pairs;
  }

  function ports(node: WorkflowNode, direction: PortDirection) {
    const allowed = direction === "inputs" ? node.kind !== "star" : node.kind !== "human_gate";
    const items = node[direction] ?? [];
    if (!allowed && !items.length) return;
    const title = directions[direction] + t("端口", " port");
    const group = element("details");
    const legend = element("summary", title + " · " + items.length);
    group.append(legend);
    nodeFields[direction] = legend;
    nodeFields.ports ??= legend;
    if (!allowed) group.append(element("p", direction === "inputs"
      ? t("恒星不能声明输入端口，请移除或改节点种类。", "Stars cannot have input ports. Remove them or change the node kind.")
      : t("人工门不能声明输出端口，请移除或改节点种类。", "Human gates cannot have output ports. Remove them or change the node kind."),
    "workflow-edit-note"));
    for (const [index, port] of items.entries()) {
      const target = { direction, port };
      const id = idControl(node, target);
      const type = identifier(port.type_id);
      const modality = select(modalities);
      modality.value = port.modality;
      const custom = label(t("自定义类型 ID", "Custom type ID"), type);
      custom.hidden = validBusinessId(port.type_id);
      const types = createChoice({
        label: t("选择或新建类型", "Choose or create a type"),
        value: () => validBusinessId(port.type_id) ? JSON.stringify([port.type_id, port.modality]) : "",
        items: () => Array.from(portTypes(node, direction), ([value, p]) => ({
          value, label: p.type_id, detail: modalities[p.modality],
        })),
        current: () => available() && selected === node && properties.contains(type),
        onPick(value) {
          const match = portTypes(node, direction).get(value)!;
          port.type_id = type.value = match.type_id;
          port.modality = match.modality;
          modality.value = match.modality;
          custom.hidden = true;
          changed();
        },
        onOpen: ({ search }) => setupBusinessIdInput(search),
        createLabel: t("自定义类型…", "Custom type…"),
        onCreate(query) {
          custom.hidden = false;
          if (query) {
            type.value = query;
            type.dispatchEvent(new Event("input"));
          }
          type.focus();
          type.select();
        },
      });
      type.oninput = () => { port.type_id = type.value; types.refresh(); changed(); };
      modality.oninput = () => { port.modality = modality.value as WorkflowPort["modality"]; types.refresh(); changed(); };
      portFields.set(port, { port_id: id, type_id: types.trigger, modality });
      const removePort = button(t("移除端口…", "Remove port…"), () => remove(node, target), "danger-outline");
      removePort.setAttribute("aria-label", (direction === "inputs"
        ? t("移除输入端口 #", "Remove input port #") : t("移除输出端口 #", "Remove output port #")) + (index + 1));
      const typeField = element("div", t("类型 ID", "Type ID"), "workflow-port-type");
      typeField.append(types.root);
      group.append(row(label("#" + (index + 1) + t(" 端口 ID", " Port ID"), id),
        typeField, label(t("模态", "Modality"), modality), removePort), custom);
    }
    if (allowed) {
      const add = button(direction === "inputs" ? t("添加输入端口", "Add input port") : t("添加输出端口", "Add output port"), () => {
        const incoming = direction === "inputs";
        const reserved = items.map(p => p.port_id);
        for (const edge of graph.edges) {
          if ((incoming ? edge.to : edge.from) !== node.node_id) continue;
          const ref = incoming ? edge.input_port : edge.output_port;
          if (ref) reserved.push(ref);
        }
        const match = portTypes(node, direction).values().next().value;
        const port: WorkflowPort = {
          port_id: nextWorkflowId(incoming ? "input" : "output", reserved),
          type_id: match?.type_id ?? "text", modality: match?.modality ?? "text",
        };
        (node[direction] ??= []).push(port);
        renderNode();
        changed();
        focus(portFields.get(port)!.port_id!);
      });
      group.append(add);
      if (!items.length) nodeFields[direction] = add;
    }
    portGroups.append(group);
  }

  const portGroups = element("div", "", "workflow-port-groups");
  function refreshPorts(node: WorkflowNode) {
    const expanded = Array.from(portGroups.children, group => (group as HTMLDetailsElement).open);
    portGroups.replaceChildren();
    portFields.clear();
    delete nodeFields.inputs;
    delete nodeFields.outputs;
    delete nodeFields.ports;
    ports(node, "inputs");
    ports(node, "outputs");
    Array.from(portGroups.children).forEach((group, i) => { (group as HTMLDetailsElement).open = !!expanded[i]; });
  }

  function role(node: WorkflowNode) {
    const ref = node.profile_ref;
    if (node.kind === "human_gate" && !ref) return;
    const group = element("fieldset");
    const legend = element("legend", t("模板引用", "Template reference"));
    group.append(legend);
    nodeFields.profile_ref = legend;
    if (ref) {
      const version = element("code", ref.revision);
      version.tabIndex = 0;
      version.onfocus = () => window.getSelection()?.selectAllChildren(version);
      group.append(element("div", layers[ref.scope] + " · " + ref.profile_id), version);
    } else group.append(element("p", t("未绑定，请选择同种类的活动模板。", "Unbound. Choose an active template of the same kind.")));
    const actions = element("div", "", "workflow-edit-actions");
    if (node.kind !== "human_gate" && options.pickProfile) {
      const pick = button((ref ? t("重选", "Reselect ") : t("选择", "Choose ")) + (node.kind === "star" ? t("恒星", "star") : t("行星", "planet")), () => {
        const version = draft.generation();
        const token = ++selection;
        const current = () => token === selection && draft.current(version) && selected === node
          && properties.contains(pick) && available();
        if (!current()) return;
        options.pickProfile!({
          scope: draft.scope, node: structuredClone(node), trigger: pick, current,
          choose({ scope, profile_id, revision }) {
            if (!current()) return false;
            node.profile_ref = { scope, profile_id, revision };
            renderNode();
            changed();
            focus(nodeFields.profile_ref!);
            return true;
          },
        });
      });
      nodeFields.profile_ref = pick;
      actions.append(pick);
      if (options.session.allows("profile_save")) {
        const kind = node.kind;
        function shortcut(text: string, original?: ProfileRef) {
          const edit = button(text, () => {
            const version = draft.generation();
            editRole(options.session, kind, original?.scope ?? draft.scope, edit, original, updated => {
              if (!draft.current(version) || selected !== node || !available()) return;
              node.profile_ref = updated;
              renderNode();
              changed();
              focus(nodeFields.profile_ref!);
            });
          }, "quiet");
          actions.append(edit);
        }
        shortcut(t("新建角色", "New role"));
        if (ref) shortcut(t("编辑角色", "Edit role"), ref);
      }
    } else if (node.kind !== "human_gate") {
      group.append(element("p", t("本次连接不能选择模板。", "This connection cannot select templates.")));
    }
    if (ref) {
      const clear = button(t("解除绑定", "Unbind"), () => {
        delete node.profile_ref;
        renderNode();
        changed();
        focus(nodeFields.kind!);
      });
      clear.classList.add("danger-outline");
      if (node.kind === "human_gate") {
        group.append(element("p", t("人工门不能绑定模板。", "Human gates cannot have a template."), "workflow-edit-note"));
        nodeFields.profile_ref = clear;
      }
      actions.append(clear);
    }
    group.append(actions);
    properties.append(group);
  }

  function renderNode() {
    selection++;
    modelPicker?.close();
    modelPicker = undefined;
    properties.replaceChildren();
    nodeFields = {};
    portFields.clear();
    const node = selected;
    if (!node) return;
    const id = idControl(node);
    const kind = select(kinds);
    kind.value = node.kind;
    kind.disabled = !!node.profile_ref || node.model !== undefined;
    kind.oninput = () => {
      node.kind = kind.value as WorkflowNodeKind;
      renderNode();
      changed();
      focus(nodeFields.kind!);
    };
    nodeFields = { node_id: id, nodes: id, kind, star: kind, human_gate: kind };
    const terminal = button(t("设为终点", "Set as terminal"), () => {
      graph.terminal_ids.push(node.node_id);
      changed();
      terminalGroup.open = true;
      terminals.selectedIndex = graph.terminal_ids.length - 1;
      focus(terminals);
    });
    nodeFields.terminal_ids = terminal;
    properties.append(row(label(t("节点 ID", "Node ID"), id), label(t("种类", "Kind"), kind)), row(terminal, button(t("移除节点…", "Remove node…"), () => remove(node), "danger-outline")));
    const kindHint = element("p", t("更改种类前请先解除模板绑定并清除节点模型。",
      "Unbind the template and clear the node model before changing the node kind."));
    kindHint.hidden = !kind.disabled;
    properties.append(kindHint);
    role(node);
    if (node.kind !== "human_gate") {
      const picker: ReturnType<typeof createWorkflowModelPicker> = createWorkflowModelPicker(options.session, {
        view: "saved", node, value: () => draft.model(node), generation: draft.generation,
        current: () => available() && selected === node && picker === modelPicker,
        change(value) {
          draft.setModel(node, value);
          kind.disabled = !!node.profile_ref || node.model !== undefined;
          kindHint.hidden = !kind.disabled;
          changed();
        },
      });
      modelPicker = picker;
      nodeFields.model = picker.row;
      properties.append(picker.row);
      // Initial construction precedes mounting the dialog and its grant.
      queueMicrotask(() => { if (modelPicker === picker) void picker.refresh(); });
    }
    if (node.kind !== "star") {
      const required = select({ true: t("必经", "Required"), false: t("可选", "Optional"), "": t("默认必经", "Required by default") });
      required.value = String(node.required ?? "");
      required.oninput = () => {
        if (required.value === "") delete node.required;
        else node.required = required.value === "true";
        changed();
      };
      nodeFields.required = required;
      properties.append(label(t("阶段要求", "Stage requirement"), required));
    } else if (node.required !== undefined) {
      removeAttribute(node, "required", t("恒星不能声明必经属性", "Stars cannot have a required flag"));
    }
    if (node.kind === "planet") {
      const retry = retries(node.max_retries, true);
      retry.oninput = () => {
        if (retry.value === "") delete node.max_retries;
        else node.max_retries = Number(retry.value);
        changed();
      };
      nodeFields.max_retries = retry;
      properties.append(label(t("重试上限", "Retry limit"), retry));
    } else if (node.max_retries !== undefined) {
      removeAttribute(node, "max_retries", t("仅行星可设重试上限", "Only planets can have a retry limit"));
    }
    portGroups.replaceChildren();
    refreshPorts(node);
    properties.append(portGroups);
  }

  function removeAttribute(node: WorkflowNode, key: "required" | "max_retries", hint: string) {
    const clear = button(t("移除 ", "Remove ") + key + " = " + node[key], () => {
      delete node[key];
      renderNode();
      changed();
      focus(nodeFields.node_id!);
    });
    clear.classList.add("danger-outline");
    nodeFields[key] = clear;
    properties.append(element("p", hint, "workflow-edit-note"), clear);
  }

  function addNode(kind: WorkflowNodeKind) {
    const reserved = [...graph.nodes.map(n => n.node_id), ...graph.terminal_ids, ...graph.edges.flatMap(e => [e.from, e.to])];
    const node = { kind, node_id: nextWorkflowId(kind, reserved) };
    graph.nodes.push(node);
    selected = node;
    renderNode();
    changed();
    options.onSelectNode?.(node);
    focus(nodeFields.node_id!);
  }

  // Refresh dependent labels and hints in place. Never recreate a text
  // control in response to typing or a canvas layout/edge change.
  function update() {
    dismiss();
    const state = draft.creating ? t("新建", "Create") : graph.state === "active" ? t("已启用", "Active") : t("已归档", "Archived");
    shared.hidden = draft.scope !== "project";
    heading.textContent = layers[draft.scope] + t("群星系统 · ", " workflow · ") + state + t(" · 格式 v1", " · Format v1") + (draft.creating || draft.dirty() ? t(" · 未保存", " · Unsaved") : "");
    const problem = draft.check();
    issue.hidden = !problem;
    issue.textContent = problem ? (problem.node ? t("节点 #", "Node #") + (graph.nodes.indexOf(problem.node) + 1) + " · " : "") + problem.message : "";
    const full = graph.nodes.length >= 64;
    const hasStar = graph.nodes.some(n => n.kind === "star");
    addPlanet.disabled = addGate.disabled = full;
    addStar.disabled = full || hasStar;
    updateOptions(picker, graph.nodes.map((n, i) => "#" + (i + 1) + " · " + kinds[n.kind] + " · " + (n.node_id || t("未命名", "Untitled"))));
    picker.disabled = !selected;
    if (selected) picker.selectedIndex = graph.nodes.indexOf(selected);
    const choices = terminalChoices(graph);
    const index = terminals.selectedIndex;
    const seen = new Set<string>();
    updateOptions(terminals, graph.terminal_ids.map((id, i) => {
      const warning = seen.has(id) ? t("（重复）", " (duplicate)") : !choices.has(id) ? t("（不可用）", " (unavailable)") : "";
      seen.add(id);
      return "#" + (i + 1) + " · " + id + warning;
    }));
    if (terminals.selectedIndex < 0) terminals.selectedIndex = Math.min(Math.max(index, 0), terminals.length - 1);
    removeTerminal.disabled = terminals.length === 0;
    terminalGroup.querySelector("summary")!.textContent = t("终点 · ", "Terminals · ") + terminals.length;
    if (!selected) return;
    // A quick connection can add/remove ports without changing the
    // selection. Keep the model picker and its current read intact.
    const ports = [...selected.inputs ?? [], ...selected.outputs ?? []];
    if (portFields.size !== ports.length || ports.some(port => !portFields.has(port))) refreshPorts(selected);
    const kind = nodeFields.kind as HTMLSelectElement;
    kind.options[0].disabled = selected.kind !== "star" && hasStar;
    const terminal = nodeFields.terminal_ids as HTMLButtonElement;
    terminal.disabled = !choices.has(selected.node_id) || seen.has(selected.node_id);
    terminal.textContent = seen.has(selected.node_id) ? t("已列为终点", "Already a terminal") : t("设为终点", "Set as terminal");
    const id = nodeFields.node_id as HTMLInputElement;
    id.setCustomValidity(graph.nodes.some(n => n !== selected && n.node_id === id.value) ? t("节点 ID 重复，引用保持原样。", "Duplicate node ID. References are unchanged.") : "");
    for (const direction of ["inputs", "outputs"] as const) {
      const ports = selected[direction] ?? [];
      const ids = new Set<string>();
      const duplicates = new Set<string>();
      for (const p of ports) {
        if (ids.has(p.port_id)) duplicates.add(p.port_id);
        ids.add(p.port_id);
      }
      for (const port of ports) {
        const field = portFields.get(port)!.port_id as HTMLInputElement;
        field.setCustomValidity(duplicates.has(port.port_id) ? t("同方向端口 ID 重复，引用保持原样。", "Duplicate port ID in this direction. References are unchanged.") : "");
      }
    }
  }

  function focus(field: HTMLElement) {
    if (closed || !fields.isConnected) return false;
    const section = field.closest("details");
    if (section) section.open = true;
    if (field.tabIndex < 0) field.tabIndex = -1;
    field.focus({ preventScroll: true });
    field.scrollIntoView({ block: "nearest" });
    return true;
  }

  function selectNode(node: WorkflowNode) {
    if (node === selected) return;
    selected = node;
    renderNode();
    update();
    options.onSelectNode?.(node);
  }
  picker.oninput = () => selectNode(graph.nodes[picker.selectedIndex]);

  function focusNode(node: WorkflowNode, field: WorkflowDiagnosticField = "node_id") {
    if (closed || !graph.nodes.includes(node)) return false;
    selectNode(node);
    const target = nodeFields[field];
    if (!target) return false;
    return focus(target.matches(":disabled") ? nodeFields.node_id! : target);
  }

  function locate(target: WorkflowLocation) {
    const item = resolveWorkflowLocation(graph, target);
    if (!item || item.kind === "edge") return false;
    if (item.kind === "node" && target.field !== "terminal_ids") return focusNode(graph.nodes[item.index], target.field);
    if (target.node_id !== undefined) {
      const index = graph.terminal_ids.indexOf(target.node_id);
      if (index < 0 || index !== graph.terminal_ids.lastIndexOf(target.node_id)) return false;
      terminals.selectedIndex = index;
    }
    const field = graphFields[target.field ?? "workflow"];
    return !!field && focus(field.matches(":disabled") ? addStar : field);
  }

  function show(problem: WorkflowDraftIssue) {
    if (problem.node) {
      selectNode(problem.node);
      if (problem.port) return focus(portFields.get(problem.port)![problem.field]!);
      return focusNode(problem.node, problem.field);
    }
    if (problem.terminal !== undefined) terminals.selectedIndex = problem.terminal;
    return locate({ field: problem.field }) || focus(issue);
  }

  renderNode();
  update();
  const unsubscribe = draft.onChange(update);
  function close() {
    closed = true;
    dismiss();
    modelPicker?.close();
    unsubscribe();
    portFields.clear();
    fields.replaceChildren();
  }
  return {
    fields, focus: () => focus(name), focusNode, locate, close,
    refreshModel: () => void modelPicker?.refresh(),
    get selected() { return selected; },
    read: () => available() ? draft.read(show) : undefined,
  };
}
