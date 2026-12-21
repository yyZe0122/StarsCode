import { setupBusinessIdInput, validBusinessId } from "./business-id";
import { createChoice } from "./choice";
import { editRole } from "./profiles";
import { t } from "./i18n";
import { input, label, select } from "./provider-editor";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type {
  ProfileRef, ProfileScope, ProfileV1, WorkflowDiagnosticField, WorkflowNode, WorkflowNodeKind, WorkflowPort,
} from "./types";
import {
  terminalChoices, workflowReferences, type PortDirection, type PortTarget,
  type WorkflowDraft,
} from "./workflow-draft";
import { createWorkflowModelPicker } from "./workflow-model-picker";
import { offerDeletionUndo } from "./workflow-edges";
import { nextWorkflowId, retries } from "./workflow-fields";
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
  pickProfile(request: WorkflowProfileRequest): void;
  onSelectNode(node: WorkflowNode | undefined): void;
  onProfile(ref: ProfileRef, profile: ProfileV1): void;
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

export function createWorkflowNodeEditor(draft: WorkflowDraft, options: WorkflowNodeEditorOptions) {
  const { graph, changed } = draft;
  const fields = element("section", "", "workflow-node-editor");
  const heading = element("div", "", "workflow-node-title");
  const roleName = element("bdi");
  const properties = element("div", "", "workflow-edit-properties");
  fields.append(properties);
  let selected: WorkflowNode | undefined;
  let modelPicker: ReturnType<typeof createWorkflowModelPicker> | undefined;
  let nodeFields: Fields = {};
  const portFields = new Map<WorkflowPort, Fields>();
  let closed = false;
  let selection = 0;
  let confirmation: HTMLDialogElement | undefined;
  const available = () => !closed && fields.isConnected && !fields.hidden && options.current();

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
    if (!target && !lines.length) return apply();
    if (!lines.length) lines.push(t("没有关联连线或终点。", "No connected edges or terminals."));
    else lines.unshift(links.ambiguous ? t("存在同名项，以下引用归属不明，将全部保留。",
      "Duplicate IDs make these references ambiguous. All references below will be kept.") : t("以下关联项也将一并移除。", "These related items will also be removed."));
    confirm(t("移除", "Remove ") + title + t("？", "?"), lines, apply);
    function apply() {
      const { edges, terminal_ids } = graph;
      links.remove();
      if (!target) selected = undefined;
      renderNode();
      changed();
      if (target) return focus(nodeFields[target.direction] ?? nodeFields.node_id!);
      options.onSelectNode(undefined);
      offerDeletionUndo(draft, fields, options.current, t("已移除", "Removed ") + title, () => {
        graph.nodes.splice(index, 0, node);
        graph.edges = edges;
        graph.terminal_ids = terminal_ids;
        selectNode(node);
      });
    }
  }

  function idControl(node: WorkflowNode, target?: PortTarget) {
    const field = identifier(target ? target.port.port_id : node.node_id);
    let links: ReturnType<typeof workflowReferences> | undefined;
    field.oninput = () => {
      links ??= workflowReferences(graph, node, target);
      links.rename(field.value);
      changed("text");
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
      type.oninput = () => { port.type_id = type.value; types.refresh(); changed("text"); };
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

  function role(node: WorkflowNode, advanced: HTMLDetailsElement, refreshKind: () => void) {
    const ref = node.profile_ref;
    const kind = node.kind;
    if (ref) {
      const version = element("code", ref.revision);
      version.tabIndex = 0;
      version.onfocus = () => window.getSelection()?.selectAllChildren(version);
      const clear = button(t("解除绑定", "Unbind"), () => {
        delete node.profile_ref;
        renderNode();
        changed();
        focus(nodeFields.profile_ref ?? nodeFields.kind!);
      }, "danger-outline");
      advanced.append(element("p", layers[ref.scope] + " · " + ref.profile_id), version, clear);
      nodeFields.profile_ref = clear;
    }
    if (kind === "human_gate") {
      properties.append(element("p", t("由人工审批此阶段。", "A person reviews this stage.")));
      return;
    }
    const choose = button(ref ? t("切换角色", "Switch role") : t("选择角色", "Choose role"), () => {
      const version = draft.generation();
      const token = ++selection;
      const current = () => token === selection && draft.current(version) && selected === node
        && properties.contains(choose) && available();
      if (!current()) return;
      options.pickProfile({
        scope: draft.scope, node: structuredClone(node), trigger: choose, current,
        choose(next) {
          if (!current()) return false;
          bind(next);
          return true;
        },
      });
    });
    function bind({ scope, profile_id, revision }: ProfileRef) {
      node.profile_ref = { scope, profile_id, revision };
      renderNode();
      changed();
      focus(nodeFields.profile_ref!);
    }
    nodeFields.profile_ref = choose;
    const selector = element("div", "", "line workflow-role-line");
    const label = element("bdi", ref ? layers[ref.scope] + " · " + ref.profile_id : t("未绑定", "Unbound"));
    label.title = label.textContent!;
    selector.append(element("strong", t("角色", "Role")), label, choose);
    const prompt = element("p", ref ? t("正在读取…", "Loading…") : t("绑定角色后查看提示词。", "Bind a role to see its prompt."), "workflow-prompt");
    const actions = element("div", "", "workflow-edit-actions");
    const note = element("p", "", "workflow-shared-note");
    const picker: ReturnType<typeof createWorkflowModelPicker> = createWorkflowModelPicker(options.session, {
      view: "saved", node, value: () => draft.model(node), generation: draft.generation,
      current: () => available() && selected === node && picker === modelPicker,
      change(value) {
        draft.setModel(node, value);
        refreshKind();
        changed();
      },
      profile(profile) {
        if (!ref) return;
        if (!profile) {
          prompt.textContent = t("无法核对角色版本，请重新选择角色。", "Role revision unavailable. Reselect the role.");
          return;
        }
        roleName.textContent = roleName.title = profile.display_name;
        const text = profile.initial_prompt.replace(/\s+/g, " ").trim();
        prompt.textContent = text ? text.slice(0, 160) + (text.length > 160 ? "…" : "") : t("（空）", "(Empty)");
        options.onProfile(ref, profile);
      },
    });
    modelPicker = picker;
    nodeFields.model = picker.row;
    properties.append(selector, picker.row, element("strong", t("初始提示词", "Initial prompt")), prompt);
    if (options.session.allows("profile_save")) {
      const shortcut = (text: string, copy = false) => {
        const edit = button(text, () => {
          const version = draft.generation();
          const token = ++selection;
          const current = () => token === selection && draft.current(version) && selected === node && available();
          edit.dataset.roleDraft = JSON.stringify([draft.scope, draft.creating ? draft.draftId : graph.workflow_id, node.node_id, copy, ref?.profile_id]);
          editRole(options.session, kind, ref?.scope ?? draft.scope, edit, ref, updated => {
            if (current() && node.profile_ref === ref && node.kind === kind) bind(updated);
          }, { copy, current: () => current() && !!edit.getClientRects().length });
        });
        actions.append(edit);
      };
      if (ref) {
        note.textContent = t("编辑共享角色会影响其他引用它的节点和工作流，旧版本引用需重新绑定。",
          "Shared edits affect other nodes and workflows. References to the old revision need rebinding.");
        properties.append(note);
        shortcut(t("编辑共享角色", "Edit shared role"));
        shortcut(t("复制为新角色并绑定", "Duplicate and bind a new role"), true);
      } else shortcut(t("新建角色", "New role"));
      properties.append(actions);
    }
    queueMicrotask(() => { if (modelPicker === picker) void picker.refresh(); });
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
    roleName.textContent = roleName.title = node.profile_ref?.profile_id ?? node.node_id;
    heading.replaceChildren(element("span", kinds[node.kind], "sc-badge"), roleName);
    const advanced = group(t("高级设置", "Advanced settings"));
    const kindHint = element("p", t("更改种类前请先解除角色绑定并清除节点模型。",
      "Unbind the role and clear the node model before changing the node kind."));
    const refreshKind = () => {
      kind.disabled = !!node.profile_ref || node.model !== undefined;
      kindHint.hidden = !kind.disabled;
    };
    refreshKind();
    kind.oninput = () => {
      node.kind = kind.value as WorkflowNodeKind;
      renderNode();
      changed();
      focus(nodeFields.kind!);
    };
    nodeFields = { node_id: id, nodes: id, kind, star: kind, human_gate: kind };
    advanced.append(row(label(t("节点 ID", "Node ID"), id), label(t("种类", "Kind"), kind)), kindHint);
    role(node, advanced, refreshKind);

    const terminal = element("input");
    terminal.type = "checkbox";
    terminal.setAttribute("role", "switch");
    terminal.onchange = () => {
      if (!available()) return;
      if (terminal.checked) {
        graph.terminal_ids.push(node.node_id);
        changed();
      } else {
        const previous = graph.terminal_ids;
        graph.terminal_ids = previous.filter(id => id !== node.node_id);
        changed();
        offerDeletionUndo(draft, fields, options.current, t("已移除终点 · ", "Terminal removed · ") + node.node_id,
          () => { graph.terminal_ids = previous; });
      }
    };
    const toggle = element("label", "", "workflow-terminal");
    toggle.append(terminal, t("设为终点", "Set as terminal"));
    nodeFields.terminal_ids = terminal;
    properties.append(toggle, advanced, button(t("移除节点", "Remove node"), () => remove(node), "danger-outline"));
    if (node.kind !== "star") {
      const required = select({ true: t("必经", "Required"), false: t("可选", "Optional"), "": t("默认必经", "Required by default") });
      required.value = String(node.required ?? "");
      required.oninput = () => {
        if (required.value === "") delete node.required;
        else node.required = required.value === "true";
        changed();
      };
      nodeFields.required = required;
      advanced.append(label(t("阶段要求", "Stage requirement"), required));
    } else if (node.required !== undefined) {
      removeAttribute(advanced, node, "required", t("恒星不能声明必经属性", "Stars cannot have a required flag"));
    }
    if (node.kind === "planet") {
      const retry = retries(node.max_retries, true);
      retry.oninput = () => {
        if (retry.value === "") delete node.max_retries;
        else node.max_retries = Number(retry.value);
        changed();
      };
      nodeFields.max_retries = retry;
      advanced.append(label(t("重试上限", "Retry limit"), retry));
    } else if (node.max_retries !== undefined) {
      removeAttribute(advanced, node, "max_retries", t("仅行星可设重试上限", "Only planets can have a retry limit"));
    }
    portGroups.replaceChildren();
    refreshPorts(node);
    advanced.append(portGroups);
  }

  function removeAttribute(advanced: HTMLDetailsElement, node: WorkflowNode, key: "required" | "max_retries", hint: string) {
    const clear = button(t("移除 ", "Remove ") + key + " = " + node[key], () => {
      delete node[key];
      renderNode();
      changed();
      focus(nodeFields.node_id!);
    });
    clear.classList.add("danger-outline");
    nodeFields[key] = clear;
    advanced.append(element("p", hint, "workflow-edit-note"), clear);
  }

  function addNode(kind: WorkflowNodeKind) {
    if (!options.current() || graph.nodes.length >= 64 || kind === "star" && graph.nodes.some(node => node.kind === "star")) return;
    const reserved = [...graph.nodes.map(n => n.node_id), ...graph.terminal_ids, ...graph.edges.flatMap(e => [e.from, e.to])];
    const node = { kind, node_id: nextWorkflowId(kind, reserved) };
    graph.nodes.push(node);
    changed();
    focusNode(node);
  }

  // Refresh dependent labels and hints in place. Never recreate a text
  // control in response to typing or a canvas layout/edge change.
  function update() {
    dismiss();
    if (!selected) return;
    if (!selected.profile_ref) roleName.textContent = roleName.title = selected.node_id;
    const hasStar = graph.nodes.some(n => n.kind === "star");
    // A quick connection can add/remove ports without changing the
    // selection. Keep the model picker and its current read intact.
    const ports = [...selected.inputs ?? [], ...selected.outputs ?? []];
    if (portFields.size !== ports.length || ports.some(port => !portFields.has(port))) refreshPorts(selected);
    const kind = nodeFields.kind as HTMLSelectElement;
    kind.options[0].disabled = selected.kind !== "star" && hasStar;
    const terminal = nodeFields.terminal_ids as HTMLInputElement;
    terminal.checked = graph.terminal_ids.includes(selected.node_id);
    terminal.disabled = terminal.checked ? graph.nodes.filter(n => n.node_id === selected!.node_id).length !== 1
      : !terminalChoices(graph).has(selected.node_id);
    terminal.parentElement!.title = terminal.disabled
      ? t("须为唯一的非恒星节点，且没有前置或产物后继。", "Use a unique non-star node with no outgoing prerequisite or artifact edges.") : "";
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
    for (let section = field.closest("details"); section; section = section.parentElement?.closest("details") ?? null) section.open = true;
    if (field.tabIndex < 0) field.tabIndex = -1;
    field.focus({ preventScroll: true });
    field.scrollIntoView({ block: "nearest" });
    return true;
  }

  function selectNode(node: WorkflowNode) {
    if (node !== selected) {
      selected = node;
      renderNode();
      update();
      fields.scrollTop = 0;
    }
    options.onSelectNode(node);
  }

  function focusNode(node: WorkflowNode, field?: WorkflowDiagnosticField, port?: WorkflowPort) {
    if (closed || !graph.nodes.includes(node)) return false;
    selectNode(node);
    if (!field) return true;
    const specific = port && portFields.get(port)?.[field];
    const target = specific ?? nodeFields[field] ?? (["type_id", "port_id", "modality"].includes(field)
      ? nodeFields.ports : undefined) ?? nodeFields.node_id!;
    return focus(target.matches(":disabled") ? nodeFields.node_id! : target);
  }

  const unsubscribe = draft.onChange(update);
  function clear() {
    selected = undefined;
    renderNode();
  }
  function close() {
    closed = true;
    dismiss();
    clear();
    unsubscribe();
  }
  return {
    fields, heading, focusNode, addNode, clear, close,
    refreshModel: () => void modelPicker?.refresh(),
    get selected() { return selected; },
  };
}
