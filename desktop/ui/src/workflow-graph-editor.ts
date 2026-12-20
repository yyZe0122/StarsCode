import { bindContextMenu, controlItem, menuButton, openContextMenu } from "./context-menu";
import { iconButton, iconReason } from "./star-icons";
import { t } from "./i18n";
import { createProfileReader, sameProfile } from "./profiles";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { ProfileRef, WorkflowDiagnosticField, WorkflowV1 } from "./types";
import { createWorkflowCanvas } from "./workflow-canvas";
import { createQuickConnect } from "./workflow-connect-ui";
import { resolveWorkflowLocation, type WorkflowLocation } from "./workflow-diagnostics";
import { terminalChoices, type WorkflowDraft, type WorkflowDraftIssue } from "./workflow-draft";
import { createWorkflowSettings } from "./workflow-fields";
import { checkConnections, createWorkflowEdges } from "./workflow-edges";
import { createWorkflowNodeEditor } from "./workflow-node-editor";
import { createWorkflowProfilePicker, workflowProfilePage } from "./workflow-profile-picker";
import "./workflow-graph-editor.css";

type Panel = "nodes" | "edges" | "settings";

interface EditorActions {
  rename(): void;
  preflight(): void;
  details(): void;
  edgeState(): void;
}

export function createWorkflowGraphEditor(draft: WorkflowDraft, session: ThreadSession, current: () => boolean, actions: EditorActions) {
  const { graph } = draft;
  const fields = element("fieldset", "", "workflow-graph-editor");
  fields.setAttribute("aria-label", t("编辑群星系统", "Edit workflow"));
  const toolbar = element("div", "", "workflow-graph-toolbar");
  const add = iconButton(element("button", "", "quiet context-trigger"), "plus", t("添加节点", "Add node"));
  add.setAttribute("aria-haspopup", "menu");
  const link = element("button", t("连线", "Connect"), "quiet");
  const fit = iconButton(element("button", "", "quiet"), "fit", t("适应画布", "Fit canvas"));
  const more = menuButton(t("星链操作", "Chain actions"));
  const content = element("div", "", "workflow-graph-content");
  const drawing = element("div", "", "workflow-graph-drawing");
  const inspector = element("aside", "", "workflow-inspector");
  const header = element("div", "", "line workflow-inspector-header");
  const title = element("h3");
  const dismiss = iconButton(element("button", "", "quiet"), "close", t("关闭属性 (Esc)", "Close inspector (Esc)"));
  header.append(title, dismiss);
  const footer = element("div", "", "line workflow-graph-status");
  const count = element("span");
  const problem = element("button", "", "quiet workflow-graph-problem");
  const hint = element("p", "", "workflow-graph-hint");
  hint.setAttribute("role", "status");
  const zoom = element("span");
  const less = iconButton(element("button", "", "quiet"), "minus", t("缩小", "Zoom out"));
  const plus = iconButton(element("button", "", "quiet"), "plus", t("放大", "Zoom in"));
  footer.append(count, "·", problem, less, zoom, plus);
  const settings = createWorkflowSettings(draft);
  let closed = false;
  const available = () => !closed && fields.isConnected && !fields.disabled && !fields.hidden && current();
  const picker = createWorkflowProfilePicker(session);
  const nodes = createWorkflowNodeEditor(draft, {
    session, current: available, pickProfile: picker.pick,
    onSelectNode(node) {
      show(node ? "nodes" : undefined);
      if (node) canvas.reveal(node);
      else canvas.viewport.focus({ preventScroll: true });
    },
    onProfile(ref, profile) {
      picker.remember(ref, profile);
      canvas.refreshRoles();
      showIssue();
    },
  });
  const canvas: ReturnType<typeof createWorkflowCanvas> = createWorkflowCanvas(draft, {
    current: available, role: picker.lookup,
    zoom(percent) {
      zoom.textContent = percent + "%";
      less.disabled = percent <= 10;
      plus.disabled = percent >= 200;
      iconReason(less, less.disabled ? t("已到最小比例", "Minimum zoom") : "");
      iconReason(plus, plus.disabled ? t("已到最大比例", "Maximum zoom") : "");
    },
    connecting: () => !!edges.active || quick.active,
    connect(node, pointer) {
      if (edges.active) return;
      show();
      quick.start(node, pointer);
    },
    preview: node => quick.preview(node),
    select(node) {
      if (quick.active) return quick.pick(node);
      if (edges.active) return edges.active.pick(node);
      nodes.focusNode(node);
    },
    edit: (edge, summary) => edges.inspect(edge, summary),
    editPart: edge => edges.begin(edge),
    clear: collapse,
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
      if (edges.active) controls();
      else showIssue();
      canvas.highlight(edge, original);
    },
  });
  const quick = createQuickConnect(draft, canvas, hint, {
    current: () => available() && !edges.active,
    controls, check: picker.check,
    inspect(node, field) {
      if (field === "edges") edgeList();
      else nodes.focusNode(node, field);
      canvas.reveal(node);
    },
  });
  toolbar.append(add, link, fit, more, quick.stop, quick.undo, quick.repair);
  drawing.append(canvas.viewport, quick.menu, hint);
  inspector.append(header, nodes.fields, edges.fields, settings.fields);
  content.append(drawing, inspector);
  fields.append(toolbar, content, footer);

  function controls() {
    const editing = !!edges.active || quick.active;
    problem.disabled = editing;
    quick.controls(!!edges.active, nodes.selected);
    add.disabled = link.disabled = more.disabled = editing;
    const reason = editing ? t("请先完成或取消连线", "Finish or cancel the connection first") : "";
    iconReason(add, reason);
    iconReason(more, reason);
    link.textContent = draft.edge ? t("继续连线", "Resume edge") : t("连线", "Connect");
    link.disabled ||= !draft.edge && graph.edges.length >= 256;
    count.textContent = graph.nodes.length + t(" 个节点", " nodes");
    if (!quick.active) hint.textContent = "";
    if (fields.isConnected) actions.edgeState();
  }

  function show(panel?: Panel) {
    if (panel !== "nodes" && nodes.selected) nodes.clear();
    nodes.fields.hidden = panel !== "nodes";
    edges.fields.hidden = panel !== "edges";
    settings.fields.hidden = panel !== "settings";
    title.replaceChildren(panel === "nodes" ? nodes.heading : panel === "settings"
      ? t("星链设置", "Chain settings") : t("连线", "Edges"));
    inspector.hidden = !panel;
    content.classList.toggle("collapsed", !panel);
    canvas.update(nodes.selected);
    controls();
  }

  function collapse() {
    quick.cancel();
    edges.active?.collapse();
    show();
    canvas.viewport.focus({ preventScroll: true });
  }
  function edgeList() {
    show("edges");
    edges.focus();
  }
  function openSettings(field?: WorkflowDiagnosticField) {
    show("settings");
    settings.focus(field);
  }

  function menuGuard() {
    const version = draft.generation();
    return () => available() && draft.current(version) && !edges.active && !quick.active;
  }
  add.onclick = () => {
    const full = graph.nodes.length >= 64 ? t("已达 64 个节点上限", "The limit is 64 nodes") : "";
    const star = graph.nodes.some(node => node.kind === "star") ? t("已有恒星，每条星链只能有一颗恒星", "A chain can only have one star") : "";
    openContextMenu(add, { current: menuGuard(), items: [
      { label: t("恒星", "Star") + (star ? t(" · 已有恒星", " · Already present") : ""), disabled: star || full, run: () => nodes.addNode("star") },
      { label: t("行星", "Planet"), disabled: full, run: () => nodes.addNode("planet") },
      { label: t("人工门", "Human gate"), disabled: full, run: () => nodes.addNode("human_gate") },
    ] });
  };
  link.onclick = () => edges.begin();
  fit.onclick = () => canvas.fit();
  less.onclick = () => canvas.zoom(1 / 1.2);
  plus.onclick = () => canvas.zoom(1.2);
  bindContextMenu(canvas.viewport, () => ({ current: menuGuard(), items: [
    controlItem(fit), controlItem(add, t("添加节点…", "Add node…")),
    { label: t("完整连线列表", "All edges"), run: edgeList },
  ] }));
  more.onclick = () => openContextMenu(more, { current: menuGuard(), items: [
    { label: t("星链设置", "Chain settings"), run: () => openSettings() },
    { label: t("完整连线列表", "All edges") + " · " + graph.edges.length, run: edgeList },
    { label: t("手动预检", "Run preflight"), run: actions.preflight },
    { label: t("查看来源和版本", "View source and revision"), run: actions.details },
  ] });
  dismiss.onclick = collapse;

  function escape() {
    if (!available()) return false;
    if (quick.active) quick.cancel(true);
    else if (!inspector.hidden) collapse();
    else return false;
    return true;
  }

  function locate(target: WorkflowLocation): boolean {
    const item = resolveWorkflowLocation(graph, target);
    if (!available() || !item || edges.active || quick.active) return false;
    const field = target.field;
    if (item.kind === "edge") edges.begin(graph.edges[item.index], field);
    else if (item.kind === "node") {
      const node = graph.nodes[item.index];
      if (field === "layout" || field === "x" || field === "y") {
        nodes.focusNode(node);
        canvas.focus(node);
      } else if (field === "edges" || field === "delegate") {
        nodes.focusNode(node);
        link.focus();
      } else nodes.focusNode(node, field);
    } else if (field === "edges") {
      if (graph.edges.length) edgeList();
      else link.focus();
    } else if (field === "nodes" || field === "star") {
      const duplicate = graph.nodes.filter(node => node.kind === "star")[1];
      if (duplicate) nodes.focusNode(duplicate, "kind");
      else add.focus();
    } else if (field === "terminal_ids" && !graph.terminal_ids.length) {
      const choices = terminalChoices(graph);
      const node = graph.nodes.find(n => choices.has(n.node_id));
      if (node) nodes.focusNode(node, field);
      else add.focus();
    } else if (field === "display_name" || field === "workflow_id" && draft.creating && !graph.display_name) actions.rename();
    else openSettings(field);
    return true;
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

  let remote: { text: string; open: () => void; warning: boolean } | undefined;
  function status(text: string, open: () => void, warning = false) {
    remote = { text, open, warning };
    showIssue();
  }

  function update() {
    remote = undefined;
    quick.cancel();
    if (scope !== draft.scope) void checkScope();
    if (edges.active) return;
    canvas.update(nodes.selected);
    edges.update();
    showIssue();
  }

  const unfinished = t("有未完成的连线，请继续连线，添加或取消。", "Resume the unfinished edge and add or cancel it.");
  function problemText() {
    return draft.edge ? unfinished : (draft.check() ?? issue())?.message ?? "";
  }
  function showIssue() {
    const error = draft.edge ? { field: "edges" as const, message: unfinished } : draft.check() ?? issue();
    const where = error && "edge" in error && error.edge ? t("连线 #", "Edge #") + (graph.edges.indexOf(error.edge) + 1) + " · "
      : error?.node ? t("节点 #", "Node #") + (graph.nodes.indexOf(error.node) + 1) + " · " : "";
    problem.textContent = error ? where + error.message : remote?.text ?? t("草稿检查通过", "Draft checks passed");
    problem.title = problem.textContent;
    problem.classList.toggle("warning", !!error || !!remote?.warning);
    problem.setAttribute("aria-label", problem.textContent);
    problem.onclick = () => {
      if (error) read();
      else if (remote) remote.open();
      else actions.preflight();
    };
    controls();
  }

  function focusIssue(first: WorkflowDraftIssue) {
    if (first.node) nodes.focusNode(first.node, first.field, first.port);
    else locate({ field: first.field });
  }

  function read(): WorkflowV1 | undefined {
    if (!available()) return;
    if (quick.active) {
      quick.cancel(true);
      return;
    }
    if (edges.active || draft.edge) {
      if (edges.active) edges.active.focus();
      else edges.begin();
      return;
    }
    const snapshot = draft.read(focusIssue);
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
    canvas.viewport.focus({ preventScroll: true });
  }

  // A workflow stores only exact role references. Resolve the card labels
  // without waiting for a node to be selected or delaying canvas creation.
  async function loadRoles() {
    const reader = createProfileReader(session, available);
    for (const node of graph.nodes) {
      const ref = node.profile_ref;
      if (!reader.current()) return;
      if (!ref || picker.lookup(node)) continue;
      try {
        const { profile } = await reader.get(ref, ref.scope);
        if (!reader.current()) return;
        if (profile.state === "active") picker.remember(ref, profile);
      } catch {
        // Keep an unverified reference visible. Selecting it offers repair.
      }
    }
    if (reader.current()) {
      canvas.refreshRoles();
      showIssue();
    }
  }

  show();
  update();
  const unsubscribe = draft.onChange(update);
  const initial = new ResizeObserver(() => {
    if (!canvas.viewport.clientWidth || !canvas.viewport.clientHeight) return;
    initial.disconnect();
    canvas.fit();
  });
  initial.observe(canvas.viewport);
  queueMicrotask(loadRoles);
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
    initial.disconnect();
    unsubscribe();
    picker.close();
    canvas.cancelDrag();
    nodes.close();
    fields.replaceChildren();
  }
  function refreshModel() {
    if (unverified.size) void checkScope();
    nodes.refreshModel();
    void loadRoles();
  }
  return { fields, focus, read, locate, close, refreshModel, status, escape, problemText, saved: settings.update,
    get connecting() { return !!edges.active || quick.active; },
    get pendingEdge() { return !!draft.edge; } };
}
