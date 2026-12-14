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
import "./workflow-node-editor.css";

const layers = { global: "全局", workspace: "工作区", project: "项目" };
const kinds = { star: "恒星", planet: "行星", human_gate: "人工门" };
const directions = { inputs: "输入", outputs: "输出" };
const modalities = { text: "文本", image: "图片", video: "视频" };
const edgeKinds = { delegate: "委派", precedes: "前置", artifact: "产物", rework: "返工" };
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

function button(text: string, click: () => void) {
  const control = element("button", text);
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
  field.pattern = "[a-z][a-z0-9_\\-]{0,63}";
  field.title = "小写字母开头，只含小写字母、数字、下划线和连字符，最多 64 位";
  return field;
}

// An out-of-range value on a physical read stays visible until corrected.
function retries(value: number | undefined, inherit = false) {
  const field = element("select");
  if (inherit) field.add(new Option("沿用默认值", ""));
  for (let i = 0; i <= 8; i++) field.add(new Option(String(i), String(i)));
  if (value !== undefined && !(value >= 0 && value <= 8)) {
    field.add(new Option(String(value) + "（超出范围）", String(value)));
  }
  field.value = String(value ?? "");
  return field;
}

function updateOptions(field: HTMLSelectElement, labels: string[]) {
  if (field.length > labels.length) field.length = labels.length;
  labels.forEach((text, index) => {
    const option = field.options[index];
    if (!option) field.add(new Option(text));
    else if (option.text !== text) option.text = text;
  });
}

export function createWorkflowNodeEditor(draft: WorkflowDraft, options: WorkflowNodeEditorOptions) {
  const { graph, scope, changed } = draft;
  const fields = element("fieldset", "", "workflow-node-editor");
  const heading = element("legend");
  const issue = button("", () => {
    const problem = draft.check();
    if (problem) show(problem);
  });
  issue.className = "quiet workflow-edit-issue";
  fields.append(heading, issue);
  if (scope === "project") fields.append(element("p",
    "项目群星系统可随 Git 分享，请勿填写凭据或宿主配置。覆盖同名活动图只能改显示名、布局或降低预算。", "workflow-edit-note"));

  const header = group("群星系统与预算");
  header.open = draft.creating;
  const id = identifier(graph.workflow_id);
  id.readOnly = !draft.creating;
  id.oninput = () => { graph.workflow_id = id.value; changed(); };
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
    changed();
  };
  const limits = graph.limits;
  const defaults = retries(limits.default_node_retries);
  const reworks = retries(limits.max_reworks_per_edge);
  const total = input(String(limits.max_total_attempts));
  total.type = "number";
  total.required = true;
  total.min = "1";
  total.max = "1024";
  defaults.oninput = () => { limits.default_node_retries = Number(defaults.value); changed(); };
  reworks.oninput = () => { limits.max_reworks_per_edge = Number(reworks.value); changed(); };
  total.oninput = () => { limits.max_total_attempts = total.valueAsNumber; changed(); };
  header.append(row(label(id.readOnly ? "群星系统 ID · 只读" : "群星系统 ID", id), label("显示名", name)),
    row(label("默认重试", defaults), label("单边返工上限", reworks), label("总尝试上限", total)),
    element("p", "总尝试为 1–1024，至少覆盖恒星一次、各终点及其前置中的每颗行星各一次。"));

  const terminalGroup = group("终点");
  const terminals = element("select");
  terminals.size = 3;
  const removeTerminal = button("移除所选终点…", () => {
    const index = terminals.selectedIndex;
    if (index < 0) return;
    confirm("移除终点 #" + (index + 1) + " · " + graph.terminal_ids[index] + "？", ["保留节点和连线。"], () => {
      graph.terminal_ids.splice(index, 1);
      changed();
      (terminals.length ? terminals : terminalGroup.querySelector("summary")!).focus();
    });
  });
  terminalGroup.append(label("已指定的终点", terminals), removeTerminal,
    element("p", "在节点属性中指定终点。终点不能是恒星，也不能再引出前置或产物连线。"));
  const picker = element("select");
  const addStar = button("添加恒星", () => addNode("star"));
  const addPlanet = button("添加行星", () => addNode("planet"));
  const addGate = button("添加人工门", () => addNode("human_gate"));
  const properties = element("div", "", "workflow-edit-properties");
  const nodes = element("div", "", "workflow-edit-actions");
  nodes.append(addStar, addPlanet, addGate);
  fields.append(header, terminalGroup, nodes, label("编辑节点", picker), properties);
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
    const cancel = button("取消", dismiss);
    const accept = button("确认移除", () => {
      if (confirmation !== dialog || !draft.current(version) || !available()) return;
      dismiss();
      apply();
    });
    dialog.append(element("h3", title), list, row(cancel, accept));
    dialog.oncancel = event => { event.preventDefault(); dismiss(); };
    confirmation = dialog;
    fields.closest("dialog")!.append(dialog);
    dialog.show();
    cancel.focus();
  }

  function dismiss() {
    confirmation?.close();
    confirmation?.remove();
    confirmation = undefined;
  }

  function remove(node: WorkflowNode, target?: PortTarget) {
    const links = workflowReferences(graph, node, target);
    const index = graph.nodes.indexOf(node);
    const title = "节点 #" + (index + 1) + " · " + (node.node_id || "未命名")
      + (target ? " 的" + directions[target.direction] + "端口 #" + (node[target.direction]!.indexOf(target.port) + 1)
        + " · " + (target.port.port_id || "未命名") : "");
    const lines = links.edges.map(edge => {
      const from = edge.from + (edge.output_port === undefined ? "" : "." + edge.output_port);
      const to = edge.to + (edge.input_port === undefined ? "" : "." + edge.input_port);
      return "连线 #" + (graph.edges.indexOf(edge) + 1) + " · " + edgeKinds[edge.kind] + " " + edge.edge_id + " · " + from + " → " + to;
    });
    for (const i of links.terminals) lines.push("终点 #" + (i + 1) + " · " + graph.terminal_ids[i]);
    if (!lines.length) lines.push("没有关联连线或终点。");
    else lines.unshift(links.ambiguous ? "存在同名项，以下引用归属不明，将全部保留。" : "以下关联项也将一并移除。");
    confirm("移除" + title + "？", lines, () => {
      links.remove();
      if (!target) selected = graph.nodes[Math.min(index, graph.nodes.length - 1)];
      renderNode();
      changed();
      if (!target) options.onSelectNode?.(selected);
      focus(target ? nodeFields[target.direction] ?? nodeFields.node_id! : selected ? picker : addStar);
    });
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

  function ports(node: WorkflowNode, direction: PortDirection) {
    const allowed = direction === "inputs" ? node.kind !== "star" : node.kind !== "human_gate";
    const items = node[direction] ?? [];
    if (!allowed && !items.length) return;
    const title = directions[direction] + "端口";
    const group = element("fieldset");
    const legend = element("legend", title + " · " + items.length);
    group.append(legend);
    nodeFields[direction] = legend;
    nodeFields.ports ??= legend;
    if (!allowed) group.append(element("p", kinds[node.kind] + "不能声明" + title + "，请移除或改节点种类。", "workflow-edit-note"));
    for (const [index, port] of items.entries()) {
      const target = { direction, port };
      const id = idControl(node, target);
      const type = identifier(port.type_id);
      const modality = select(modalities);
      modality.value = port.modality;
      type.oninput = () => { port.type_id = type.value; changed(); };
      modality.oninput = () => { port.modality = modality.value as WorkflowPort["modality"]; changed(); };
      portFields.set(port, { port_id: id, type_id: type, modality });
      const removePort = button("移除端口…", () => remove(node, target));
      removePort.setAttribute("aria-label", "移除" + title + " #" + (index + 1));
      group.append(row(label("#" + (index + 1) + " 端口 ID", id), label("类型 ID", type), label("模态", modality), removePort));
    }
    if (allowed) {
      const add = button("添加" + title, () => {
        const port: WorkflowPort = { port_id: "", type_id: "", modality: "text" };
        (node[direction] ??= []).push(port);
        renderNode();
        changed();
        focus(portFields.get(port)!.port_id!);
      });
      group.append(add);
      if (!items.length) nodeFields[direction] = add;
    }
    properties.append(group);
  }

  function role(node: WorkflowNode) {
    const ref = node.profile_ref;
    if (node.kind === "human_gate" && !ref) return;
    const group = element("fieldset");
    const legend = element("legend", "模板引用");
    group.append(legend);
    nodeFields.profile_ref = legend;
    if (ref) {
      const version = element("code", ref.revision);
      version.tabIndex = 0;
      version.onfocus = () => window.getSelection()?.selectAllChildren(version);
      group.append(element("div", layers[ref.scope] + " · " + ref.profile_id), version);
    } else group.append(element("p", "未绑定，请选择同种类的活动模板。"));
    const actions = element("div", "", "workflow-edit-actions");
    if (node.kind !== "human_gate" && options.pickProfile) {
      const pick = button((ref ? "重选" : "选择") + (node.kind === "star" ? "恒星" : "行星"), () => {
        const version = draft.generation();
        const token = ++selection;
        const current = () => token === selection && draft.current(version) && selected === node
          && properties.contains(pick) && available();
        if (!current()) return;
        options.pickProfile!({
          scope, node: structuredClone(node), trigger: pick, current,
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
    } else if (node.kind !== "human_gate") {
      group.append(element("p", "本次连接不能选择模板。"));
    }
    if (ref) {
      const clear = button("解除绑定", () => {
        delete node.profile_ref;
        renderNode();
        changed();
        focus(nodeFields.kind!);
      });
      if (node.kind === "human_gate") {
        group.append(element("p", "人工门不能绑定模板。", "workflow-edit-note"));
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
    const terminal = button("设为终点", () => {
      graph.terminal_ids.push(node.node_id);
      changed();
      terminalGroup.open = true;
      terminals.selectedIndex = graph.terminal_ids.length - 1;
      focus(terminals);
    });
    nodeFields.terminal_ids = terminal;
    properties.append(row(label("节点 ID", id), label("种类", kind)), row(terminal, button("移除节点…", () => remove(node))));
    const kindHint = element("p", "更改种类前请先解除模板绑定并清除节点模型。");
    kindHint.hidden = !kind.disabled;
    properties.append(kindHint);
    role(node);
    if (node.kind !== "human_gate") {
      const picker: ReturnType<typeof createWorkflowModelPicker> = createWorkflowModelPicker(options.session, {
        view: "saved", node, value: () => node.model,
        current: () => available() && selected === node && picker === modelPicker,
        change(value) {
          if (value === undefined) delete node.model;
          else node.model = value;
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
      const required = select({ true: "必经", false: "可选", "": "默认必经" });
      required.value = String(node.required ?? "");
      required.oninput = () => {
        if (required.value === "") delete node.required;
        else node.required = required.value === "true";
        changed();
      };
      nodeFields.required = required;
      properties.append(label("阶段要求", required));
    } else if (node.required !== undefined) {
      removeAttribute(node, "required", "恒星不能声明必经属性");
    }
    if (node.kind === "planet") {
      const retry = retries(node.max_retries, true);
      retry.oninput = () => {
        if (retry.value === "") delete node.max_retries;
        else node.max_retries = Number(retry.value);
        changed();
      };
      nodeFields.max_retries = retry;
      properties.append(label("重试上限", retry));
    } else if (node.max_retries !== undefined) {
      removeAttribute(node, "max_retries", "仅行星可设重试上限");
    }
    ports(node, "inputs");
    ports(node, "outputs");
  }

  function removeAttribute(node: WorkflowNode, key: "required" | "max_retries", hint: string) {
    const clear = button("移除 " + key + " = " + node[key], () => {
      delete node[key];
      renderNode();
      changed();
      focus(nodeFields.node_id!);
    });
    nodeFields[key] = clear;
    properties.append(element("p", hint, "workflow-edit-note"), clear);
  }

  function addNode(kind: WorkflowNodeKind) {
    const node = { kind, node_id: "" };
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
    const state = draft.creating ? "新建" : graph.state === "active" ? "已启用" : "已归档";
    heading.textContent = layers[scope] + "群星系统 · " + state + " · 格式 v1" + (draft.creating || draft.dirty() ? " · 未保存" : "");
    const problem = draft.check();
    issue.hidden = !problem;
    issue.textContent = problem ? (problem.node ? "节点 #" + (graph.nodes.indexOf(problem.node) + 1) + " · " : "") + problem.message : "";
    const full = graph.nodes.length >= 64;
    const hasStar = graph.nodes.some(n => n.kind === "star");
    addPlanet.disabled = addGate.disabled = full;
    addStar.disabled = full || hasStar;
    updateOptions(picker, graph.nodes.map((n, i) => "#" + (i + 1) + " · " + kinds[n.kind] + " · " + (n.node_id || "未命名")));
    picker.disabled = !selected;
    if (selected) picker.selectedIndex = graph.nodes.indexOf(selected);
    const choices = terminalChoices(graph);
    const index = terminals.selectedIndex;
    const seen = new Set<string>();
    updateOptions(terminals, graph.terminal_ids.map((id, i) => {
      const warning = seen.has(id) ? "（重复）" : !choices.has(id) ? "（不可用）" : "";
      seen.add(id);
      return "#" + (i + 1) + " · " + id + warning;
    }));
    if (terminals.selectedIndex < 0) terminals.selectedIndex = Math.min(Math.max(index, 0), terminals.length - 1);
    removeTerminal.disabled = terminals.length === 0;
    terminalGroup.querySelector("summary")!.textContent = "终点 · " + terminals.length;
    if (!selected) return;
    const kind = nodeFields.kind as HTMLSelectElement;
    kind.options[0].disabled = selected.kind !== "star" && hasStar;
    const terminal = nodeFields.terminal_ids as HTMLButtonElement;
    terminal.disabled = !choices.has(selected.node_id) || seen.has(selected.node_id);
    terminal.textContent = seen.has(selected.node_id) ? "已列为终点" : "设为终点";
    const id = nodeFields.node_id as HTMLInputElement;
    id.setCustomValidity(graph.nodes.some(n => n !== selected && n.node_id === id.value) ? "节点 ID 重复，引用保持原样。" : "");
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
        field.setCustomValidity(duplicates.has(port.port_id) ? "同方向端口 ID 重复，引用保持原样。" : "");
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
    fields, focus: () => focus(draft.creating ? id : name), focusNode, locate, close,
    refreshModel: () => void modelPicker?.refresh(),
    get selected() { return selected; },
    read: () => available() ? draft.read(show) : undefined,
  };
}
