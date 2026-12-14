import { t } from "./i18n";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { WorkflowV1 } from "./types";
import { createWorkflowCanvas } from "./workflow-canvas";
import { resolveWorkflowLocation, type WorkflowLocation } from "./workflow-diagnostics";
import type { WorkflowDraft } from "./workflow-draft";
import { checkConnections, createWorkflowEdges } from "./workflow-edges";
import { createWorkflowNodeEditor } from "./workflow-node-editor";
import { createWorkflowProfilePicker } from "./workflow-profile-picker";
import "./workflow-graph-editor.css";

type Panel = "nodes" | "edges";

export function createWorkflowGraphEditor(draft: WorkflowDraft, session: ThreadSession, current: () => boolean) {
  const { graph } = draft;
  const fields = element("fieldset", "", "workflow-graph-editor");
  fields.setAttribute("aria-label", t("编辑群星系统", "Edit workflow"));
  const toolbar = element("div", "", "workflow-graph-toolbar");
  const properties = element("button", t("节点属性", "Node properties"));
  const links = element("button");
  const add = element("button", t("添加连线", "Add edge"));
  const center = element("button", t("定位节点", "Locate node"), "quiet");
  const problem = element("button", "", "quiet workflow-graph-problem");
  for (const button of [properties, links, add, center, problem]) button.type = "button";
  toolbar.append(properties, links, add, center);
  const content = element("div", "", "workflow-graph-content");
  const drawing = element("div", "", "workflow-graph-drawing");
  const hint = element("p", "", "workflow-graph-hint");
  let owner: HTMLDialogElement | null = null;
  let closed = false;
  const available = () => !closed && fields.isConnected && !fields.disabled && current();

  const picker = createWorkflowProfilePicker(session);
  const nodes = createWorkflowNodeEditor(draft, {
    session, current: available,
    // A recovered draft can outlive its original ACK. The picker checks the
    // current connection before listing any roles.
    pickProfile: picker.pick,
    onSelectNode(node) {
      canvas.update(node);
      if (node) canvas.reveal(node);
    },
  });
  const canvas: ReturnType<typeof createWorkflowCanvas> = createWorkflowCanvas(draft, {
    current: available,
    connecting: () => !!edges.active,
    select(node) {
      if (edges.active) return edges.active.pick(node);
      show("nodes");
      nodes.focusNode(node);
    },
    edit: edge => edges.begin(edge),
  });
  const edges = createWorkflowEdges(draft, {
    current: available,
    open() {
      show("edges");
      owner = fields.closest("dialog");
      owner?.addEventListener("cancel", cancelEdge, true);
    },
    reveal: canvas.reveal,
    highlight(edge, original) {
      controls();
      canvas.highlight(edge, original);
    },
  });
  drawing.append(canvas.viewport, hint);
  content.append(drawing, nodes.fields, edges.fields);
  fields.append(toolbar, problem, content);

  function controls() {
    const editing = !!edges.active;
    if (!editing) owner?.removeEventListener("cancel", cancelEdge, true);
    properties.disabled = links.disabled = editing;
    add.disabled = editing || graph.edges.length >= 256;
    center.disabled = editing || !nodes.selected;
    links.textContent = t("连线 · ", "Edges · ") + graph.edges.length;
    problem.hidden = editing || !problem.textContent;
    hint.textContent = editing ? t("点选节点设置端点，确认后才更改连线。Esc 取消。",
      "Select nodes to set endpoints. Confirm to update the edge. Press Esc to cancel.")
      : t("点选节点编辑属性。拖动或用方向键移动，Shift 微调。未移动的自动位置不保存。",
        "Select a node to edit its properties. Drag or use arrow keys to move it. Hold Shift for smaller steps. Automatic positions are saved only after you move them.");
  }

  function show(panel?: Panel) {
    nodes.fields.hidden = panel !== "nodes";
    edges.fields.hidden = panel !== "edges";
    properties.setAttribute("aria-expanded", String(!nodes.fields.hidden));
    links.setAttribute("aria-expanded", String(!edges.fields.hidden));
    content.classList.toggle("collapsed", !panel);
    if (panel !== "edges") canvas.highlight();
  }

  properties.onclick = () => show(nodes.fields.hidden ? "nodes" : undefined);
  links.onclick = () => show(edges.fields.hidden ? "edges" : undefined);
  add.onclick = () => edges.begin();
  center.onclick = () => {
    if (!nodes.selected) return;
    canvas.highlight();
    canvas.focus(nodes.selected);
  };
  // The parent dialog can still own focus, e.g. on its Save button.
  function cancelEdge(event: Event) {
    if (event.target !== owner || !edges.active || !available()) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    edges.active.cancel();
  }
  fields.onkeydown = event => {
    if (event.isComposing || event.key !== "Escape" || !edges.active || !available()) return;
    event.preventDefault();
    event.stopPropagation();
    edges.active.cancel();
  };

  function locate(target: WorkflowLocation): boolean {
    const item = resolveWorkflowLocation(graph, target);
    if (!available() || !item || edges.active) return false;
    if (item.kind === "edge") {
      edges.begin(graph.edges[item.index], target.field);
      return true;
    }
    if (item.kind === "graph" && target.field === "edges") {
      show("edges");
      edges.focus();
      return true;
    }
    show("nodes");
    if (item.kind === "node") {
      const node = graph.nodes[item.index];
      canvas.reveal(node);
      if (target.field === "layout" || target.field === "x" || target.field === "y") {
        nodes.focusNode(node);
        canvas.focus(node);
        return true;
      }
      if (target.field === "edges" || target.field === "delegate") {
        nodes.focusNode(node);
        if (!add.disabled) add.focus();
        return true;
      }
    }
    return nodes.locate(target);
  }

  function issue(): ReturnType<typeof checkConnections> {
    for (const node of graph.nodes) {
      const message = picker.check(node);
      if (message) return { node, field: "profile_ref", message };
    }
    return checkConnections(graph);
  }

  function update() {
    if (edges.active) return;
    canvas.update(nodes.selected);
    edges.update();
    const error: ReturnType<typeof checkConnections> = draft.check() ?? issue();
    const where = error?.edge ? t("连线 #", "Edge #") + (graph.edges.indexOf(error.edge) + 1) + " · "
      : error?.node ? t("节点 #", "Node #") + (graph.nodes.indexOf(error.node) + 1) + " · " : "";
    problem.textContent = error ? where + error.message : "";
    controls();
  }

  function read(): WorkflowV1 | undefined {
    if (!available()) return;
    if (edges.active) {
      edges.active.focus();
      return;
    }
    const first = draft.check();
    if (first?.field === "edges") {
      locate({ field: "edges" });
      return;
    }
    if (first) show("nodes");
    const snapshot = nodes.read();
    if (!snapshot) return;
    const error = issue();
    if (!error) return snapshot;
    if (error.edge) edges.begin(error.edge, error.field);
    else if (error.node) locate({ node_id: error.node.node_id, field: error.field });
    else locate({ field: error.field });
  }

  function focus() {
    if (!available()) return;
    if (edges.active) return edges.active.focus();
    show("nodes");
    if (nodes.selected) canvas.reveal(nodes.selected);
    nodes.focus();
  }

  problem.onclick = read;
  update();
  show("nodes");
  const unsubscribe = draft.onChange(update);
  function close() {
    closed = true;
    owner?.removeEventListener("cancel", cancelEdge, true);
    unsubscribe();
    picker.close();
    canvas.close();
    nodes.close();
    fields.replaceChildren();
  }
  return { fields, focus, read, locate, close, refreshModel: nodes.refreshModel };
}
