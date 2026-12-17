import { t } from "./i18n";
import { createProfileReader, sameProfile } from "./profiles";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { ProfileRef, WorkflowV1 } from "./types";
import { createWorkflowCanvas } from "./workflow-canvas";
import { createQuickConnect } from "./workflow-connect-ui";
import { resolveWorkflowLocation, type WorkflowLocation } from "./workflow-diagnostics";
import type { WorkflowDraft } from "./workflow-draft";
import { checkConnections, createWorkflowEdges } from "./workflow-edges";
import { createWorkflowNodeEditor } from "./workflow-node-editor";
import { createWorkflowProfilePicker, workflowProfilePage } from "./workflow-profile-picker";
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
  const content = element("div", "", "workflow-graph-content");
  const drawing = element("div", "", "workflow-graph-drawing");
  const hint = element("p", "", "workflow-graph-hint");
  hint.setAttribute("role", "status");
  let owner: HTMLDialogElement | null = null;
  let closed = false;
  const available = () => !closed && fields.isConnected && !fields.disabled && !fields.hidden && current();

  const picker = createWorkflowProfilePicker(session);
  const nodes = createWorkflowNodeEditor(draft, {
    session, current: available,
    // A recovered draft can outlive its original ACK. The picker checks the
    // current connection before listing any roles.
    pickProfile: picker.pick,
    onSelectNode(node) {
      canvas.update(node);
      controls();
      if (node) canvas.reveal(node);
    },
  });
  const canvas: ReturnType<typeof createWorkflowCanvas> = createWorkflowCanvas(draft, {
    current: available,
    connecting: () => !!edges.active || quick.active,
    connect: (node, pointer) => quick.start(node, pointer),
    preview: node => quick.preview(node),
    select(node) {
      if (quick.active) return quick.pick(node);
      if (edges.active) return edges.active.pick(node);
      show("nodes");
      nodes.focusNode(node);
    },
    edit: edge => edges.begin(edge),
  });
  const edges = createWorkflowEdges(draft, {
    current: available,
    open() {
      quick.cancel();
      canvas.cancelDrag();
      show("edges");
    },
    reveal: canvas.reveal,
    highlight(edge, original) {
      controls();
      canvas.highlight(edge, original);
    },
  });
  const quick = createQuickConnect(draft, canvas, hint, {
    current: () => available() && !edges.active,
    controls, check: picker.check,
    inspect(node, field) {
      if (field === "edges") {
        show("edges");
        edges.focus();
      } else {
        show("nodes");
        nodes.focusNode(node, field);
      }
      canvas.reveal(node);
    },
  });
  toolbar.append(properties, links, add, quick.stop, quick.undo, quick.repair, center);
  drawing.append(canvas.viewport, quick.menu, hint);
  content.append(drawing, nodes.fields, edges.fields);
  fields.append(toolbar, problem, content);

  function controls() {
    const editing = !!edges.active || quick.active;
    if (editing) {
      owner = fields.closest("dialog");
      owner?.addEventListener("cancel", cancelEdge, true);
    } else owner?.removeEventListener("cancel", cancelEdge, true);
    quick.controls(!!edges.active, nodes.selected);
    properties.disabled = links.disabled = editing;
    add.disabled = editing || graph.edges.length >= 256;
    center.disabled = editing || !nodes.selected;
    links.textContent = t("连线 · ", "Edges · ") + graph.edges.length;
    problem.hidden = !!edges.active || !problem.textContent;
    hint.textContent = editing ? t("点选节点设置端点，确认后才更改连线。Esc 取消。",
      "Select nodes to set endpoints. Confirm to update the edge. Press Esc to cancel.")
      : t("右键节点或按 Shift+F10 拉线。点选编辑，拖动或按方向键移动，Shift 微调。自动位置不保存。",
        "Right-click or press Shift+F10 to connect. Click to edit. Drag or use arrow keys to move, Shift for fine steps. Automatic positions are not saved.");
    if (quick.active) hint.textContent = t("点选高亮目标，连线只改草稿。Esc 取消。",
      "Choose a highlighted target to update the draft. Esc cancels.");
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
    if (event.target !== owner || !edges.active && !quick.active || !available()) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    if (quick.active) quick.cancel(true);
    else edges.active?.cancel();
  }
  fields.onkeydown = event => {
    if (event.isComposing || event.defaultPrevented || (event.target as Element).closest(".workflow-edit-confirm, :popover-open") || event.key !== "Escape" || !edges.active && !quick.active || !available()) return;
    event.preventDefault();
    event.stopPropagation();
    if (quick.active) quick.cancel(true);
    else edges.active?.cancel();
  };

  function locate(target: WorkflowLocation): boolean {
    const item = resolveWorkflowLocation(graph, target);
    if (!available() || !item || edges.active || quick.active) return false;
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

  let scope = draft.scope;
  let unverified = new Map<ProfileRef, string>();

  // Keep the exact references on a scope change. A higher active version
  // can override a lower one even when the lower layer is still in range.
  async function checkScope() {
    scope = draft.scope;
    const pending = new Map<ProfileRef, string>();
    unverified = pending;
    for (const { profile_ref } of graph.nodes) {
      if (profile_ref) pending.set(profile_ref, t("正在核对新范围内的角色版本…", "Checking role versions in the new scope…"));
    }
    if (!pending.size) return;
    const current = () => pending === unverified && available();
    const reader = createProfileReader(session, current);
    let next: string | undefined;
    let message = t("此角色在新范围内已失效或被遮蔽，请重新选择。", "This role is unavailable or overridden in the new scope. Reselect it.");
    try {
      do {
        const page = await workflowProfilePage(reader, scope, next);
        if (!reader.current()) return;
        for (const ref of pending.keys()) {
          if (page.rows.some(row => sameProfile(row, ref))) pending.delete(ref);
        }
        next = page.next;
      } while (next && pending.size);
    } catch {
      message = t("无法核对新范围内的角色版本，请重新选择。", "Could not verify role versions in the new scope. Reselect the role.");
    }
    if (!current()) return;
    for (const ref of pending.keys()) pending.set(ref, message);
    showIssue();
  }

  function issue(): ReturnType<typeof checkConnections> {
    for (const node of graph.nodes) {
      const message = (node.profile_ref && unverified.get(node.profile_ref)) ?? picker.check(node);
      if (message) return { node, field: "profile_ref", message };
    }
    return checkConnections(graph);
  }

  function update() {
    quick.cancel();
    if (scope !== draft.scope) void checkScope();
    if (edges.active) return;
    canvas.update(nodes.selected);
    edges.update();
    showIssue();
  }

  function showIssue() {
    const error: ReturnType<typeof checkConnections> = draft.check() ?? issue();
    const where = error?.edge ? t("连线 #", "Edge #") + (graph.edges.indexOf(error.edge) + 1) + " · "
      : error?.node ? t("节点 #", "Node #") + (graph.nodes.indexOf(error.node) + 1) + " · " : "";
    problem.textContent = error ? where + error.message : "";
    controls();
  }

  function read(): WorkflowV1 | undefined {
    if (!available()) return;
    if (quick.active) {
      quick.cancel(true);
      return;
    }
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
  // Management can retain the editor but invalidate its grant. Cancel
  // even if the same draft is re-enabled before the next paint.
  const disabled = new MutationObserver(records => {
    if (fields.disabled || fields.hidden || records.some(record => record.oldValue !== null)) {
      quick.cancel();
      canvas.cancelDrag();
    }
  });
  disabled.observe(fields, { attributes: true, attributeFilter: ["disabled", "hidden"], attributeOldValue: true });
  function close() {
    closed = true;
    disabled.disconnect();
    quick.cancel();
    owner?.removeEventListener("cancel", cancelEdge, true);
    unsubscribe();
    picker.close();
    canvas.cancelDrag();
    nodes.close();
    fields.replaceChildren();
  }
  function refreshModel() {
    if (unverified.size) void checkScope();
    nodes.refreshModel();
  }
  return { fields, focus, read, locate, close, refreshModel };
}
