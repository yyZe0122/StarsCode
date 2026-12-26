import { t } from "./i18n";
import { workflow_get, workflow_save, type WriteGuard } from "./bridge";
import { select } from "./provider-editor";
import type { EditContext } from "./edit-queue";
import { completedConflict } from "./edit-receipt";
import { applied, conflict, interrupted, originalReceipt, overrides, pauseConflict, pendingTemplate, privateDraft, readBack, refused, resourceKey,
  safeFields, templateEdit, unknownWrite } from "./stars-edits";
import { iconButton } from "./star-icons";
import { connectTaskSummary } from "./workflow-summary";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type {
  BridgeError, GetCommandReceiptParams, ProfileScope, WorkflowDiagnostic, WorkflowGetParams, WorkflowGetResult,
  WorkflowV1, WorkflowSummary, WorkflowRef,
} from "./types";
import { workflowDetail } from "./workflow-detail";
import { diagnosticText, preflightField, resolveWorkflowLocation, workflowProblem, workflowReport, type WorkflowLocation } from "./workflow-diagnostics";
import { createWorkflowDraft, graphFields, type GraphInput } from "./workflow-draft";
import { createWorkflowGraphEditor } from "./workflow-graph-editor";
import { verifyWorkflowModels } from "./workflow-model-choice";
import { mountSavedRun, savedPreflight } from "./workflow-start";
import { ownsResource } from "./workflow-workspace";
import "./workflow-management.css";

const layers = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };
export type WorkflowAction = "create" | "save";

interface Management {
  panel: HTMLElement;
  session: ThreadSession;
  workspace: string;
  scope: ProfileScope;
  action: WorkflowAction;
  saved: WorkflowGetResult | undefined;
  budget?: WorkflowV1;
  basic: boolean;
  copy?: { id: string; name: string };
  summary(): WorkflowSummary | undefined;
  written(file: WorkflowGetResult): void;
  run(ref: WorkflowRef, name: string): void;
  authorize(): WriteGuard | undefined;
  pending(scope: ProfileScope, workflow: WorkflowV1): boolean;
  suspend(text: string, focus: boolean): void;
  finish(reload: boolean, scope: ProfileScope): void;
}

function impact(action: WorkflowAction, scope: ProfileScope, archived: boolean) {
  const shadow = scope === "global" ? t("上层同 ID 的活动图仍优先。",
    " An active workflow with the same ID in a higher scope still takes precedence.") : t("可能遮蔽下层同 ID 的活动图。", " This may override an active workflow with the same ID in a lower scope.");
  switch (action) {
    case "create": return t("仅在此层没有同 ID 文件时新建。", "Creates a workflow only if this scope has no file with the same ID.") + shadow;
    case "save": return archived ? t("整份替换此层群星系统，更改后仍为归档状态。",
      "This replaces the entire workflow in this scope and keeps it archived.")
      : t("整份替换此层群星系统，包括模板引用、预算和布局。",
        "This replaces the entire workflow in this scope, including template references, limits and layout.");
  }
}

function describe(saved: WorkflowGetResult) {
  const { workflow: { workflow_id, display_name, state }, scope, revision } = saved;
  return workflowDetail(saved, { workflow_id, display_name, state, scope, revision });
}

function samePorts(before: WorkflowV1["nodes"][number]["inputs"], after: WorkflowV1["nodes"][number]["inputs"]) {
  const left = before ?? [];
  const right = after ?? [];
  if (left.length !== right.length) return false;
  const byId = new Map(left.map(port => [port.port_id, port]));
  if (byId.size !== left.length || new Set(right.map(port => port.port_id)).size !== right.length) return false;
  return right.every(port => {
    const prior = byId.get(port.port_id);
    return prior?.type_id === port.type_id && prior.modality === port.modality;
  });
}

function sameExecution(before: WorkflowV1, after: WorkflowV1) {
  if (before.workflow_id !== after.workflow_id || before.state !== after.state
    || before.workflow_preset !== after.workflow_preset
    || before.limits.default_node_retries !== after.limits.default_node_retries
    || before.limits.max_reworks_per_edge !== after.limits.max_reworks_per_edge
    || before.limits.max_total_attempts !== after.limits.max_total_attempts) return false;
  const terminals = new Set(before.terminal_ids);
  if (terminals.size !== before.terminal_ids.length || terminals.size !== after.terminal_ids.length
    || new Set(after.terminal_ids).size !== terminals.size || after.terminal_ids.some(id => !terminals.has(id))) return false;
  if (before.nodes.length !== after.nodes.length || before.edges.length !== after.edges.length) return false;
  const nodes = new Map(before.nodes.map(node => [node.node_id, node]));
  if (nodes.size !== before.nodes.length || new Set(after.nodes.map(node => node.node_id)).size !== nodes.size) return false;
  if (!after.nodes.every(node => {
    const prior = nodes.get(node.node_id);
    return prior?.kind === node.kind && prior.model === node.model
      && (prior.kind === "star" || (prior.required !== false) === (node.required !== false))
      && prior.max_retries === node.max_retries
      && prior.profile_ref?.scope === node.profile_ref?.scope
      && prior.profile_ref?.profile_id === node.profile_ref?.profile_id
      && prior.profile_ref?.revision === node.profile_ref?.revision
      && samePorts(prior.inputs, node.inputs) && samePorts(prior.outputs, node.outputs);
  })) return false;
  const edges = new Map(before.edges.map(edge => [edge.edge_id, edge]));
  if (edges.size !== before.edges.length || new Set(after.edges.map(edge => edge.edge_id)).size !== edges.size) return false;
  return after.edges.every(edge => {
    const prior = edges.get(edge.edge_id);
    return prior?.kind === edge.kind && prior.from === edge.from && prior.to === edge.to
      && prior.output_port === edge.output_port && prior.input_port === edge.input_port
      && prior.on === edge.on && prior.max_reworks === edge.max_reworks;
  });
}

type Phase = "edit" | "confirm" | "review" | "unknown" | "done";
type FileVersion = WorkflowGetResult | "absent";

// One dialog owns the original physical target, including while a request is
// suspended. Never reconstruct the editor from a receipt or a directory row.
export function openWorkflowManagement(options: Management) {
  const { panel, session, workspace } = options;
  const copy = options.copy ? options.saved : undefined;
  let action = options.action;
  let saved = copy ? undefined : options.saved;
  let scope = options.scope;
  const grant = options.authorize()!;
  const dialog = element("dialog", "", "workflow-management");
  const header = element("header", "", "line");
  const title = element("div", "", "workflow-title");
  const heading = element("h2");
  heading.id = "workflow-operation-title";
  dialog.setAttribute("aria-labelledby", heading.id);
  const renameButton = element("button", "", "quiet workflow-name");
  renameButton.setAttribute("aria-keyshortcuts", "F2");
  const renameField = element("textarea", "", "workflow-rename");
  renameField.rows = 1;
  renameField.spellcheck = false;
  renameField.placeholder = t("输入星链名称", "Enter a chain name");
  renameField.setAttribute("aria-label", t("星链显示名", "Chain display name"));
  renameField.hidden = true;
  const layer = element("span", "", "sc-badge");
  const scopeChoice = select(layers);
  scopeChoice.setAttribute("aria-label", t("创建范围", "Create in"));
  scopeChoice.title = t("切换范围将保留草稿，重新核对角色。", "Changing scope keeps the draft and rechecks roles.");
  const version = element("span", "", "workflow-muted");
  version.setAttribute("role", "status");
  title.append(heading, renameField, layer, scopeChoice, version);
  const buttons = element("div", "", "line");
  header.append(title, buttons);
  const output = element("div", "", "workflow-feedback");
  output.setAttribute("role", "status");
  output.tabIndex = 0;
  const body = element("section", "", "workflow-review");
  body.tabIndex = 0;
  const identity = element("dl", "", "fields");
  const warning = element("p", "", "workflow-impact");
  const comparison = element("div", "", "workflow-comparison");
  body.append(identity, warning, comparison);
  dialog.append(header, output, body);
  panel.append(dialog);

  let phase: Phase = "edit";
  let epoch = 0;
  let closed = false;
  let composing = false;
  let writing = false;
  let verifying = false;
  let revision = saved?.revision ?? "absent";
  let id = saved?.workflow.workflow_id ?? "";
  let latest: WorkflowGetResult | undefined;
  let message = "";
  let shadow = "";
  const { ack } = grant;
  const instance = ack.instance_id;
  const sourceId = copy?.workflow.workflow_id ?? id;
  const draftId = copy ? JSON.stringify(["copy", copy.scope, sourceId]) : options.budget ? "upgrade" : saved ? "" : options.basic ? "basic" : "blank";
  const target = (layer: ProfileScope, key: string) => ({ scope: layer, workspace, id: key, kind: "workflow" as const });
  type Raw = GraphInput | { rename: string };
  const open = (layer: ProfileScope) => templateEdit<Raw>(target(layer, action === "create" ? sourceId : id),
    ack, revision, action === "create" || options.budget ? draftId : "");
  function occupiedDraft() {
    if (action !== "create" || !id) return false;
    const destination = templateEdit<Raw>(target(scope, id), ack, "");
    return !!destination.read() || !!destination.problem();
  }
  const occupiedMessage = t("此 ID 另有草稿，请先核对或另选 ID。", "Another draft uses this ID. Review it first or choose another ID.");
  let edit = open(scope);
  const stored = edit.read();
  let input = stored && "graph" in stored.raw ? stored.raw : undefined;
  if (!input && copy) {
    const graph = structuredClone(copy.workflow);
    graph.workflow_id = options.copy!.id;
    graph.display_name = options.copy!.name;
    delete graph.workflow_preset;
    input = { graph, attempts: String(graph.limits.max_total_attempts), followName: false, picks: [] };
  }
  const available = () => !closed && dialog.open && grant.current();
  const editing = () => phase === "edit" && available() && !(action === "create" && writing);
  const draft = !options.budget ? createWorkflowDraft(scope, saved?.workflow, input, draftId) : undefined;
  if (draft && stored && "rename" in stored.raw) draft.graph.display_name = stored.raw.rename;
  if (draft && !input && draft.creating && options.basic) {
    const graph = draft.graph;
    graph.nodes.push({ kind: "star", node_id: "star" }, { kind: "planet", node_id: "planet", required: true });
    graph.terminal_ids.push("planet");
    connectTaskSummary(graph, graph.nodes[0], graph.nodes[1]);
  }
  if (draft) id = draft.graph.workflow_id;
  if (draft?.creating) edit.setResource(resourceKey(target(scope, id)));
  const editor = draft && createWorkflowGraphEditor(draft, session, editing, {
    rename, preflight: () => void preflight(true), details,
    edgeState: () => { if (editing()) editTitle(); },
  });
  if (editor) dialog.append(editor.fields);
  const generation = () => draft?.generation() ?? 0;
  const changed = () => !!draft && (draft.creating || draft.dirty());
  const dirty = () => changed() || !!editor?.pendingEdge || !!edit.read();
  const visible = () => !panel.closest("[hidden]") && !!panel.getClientRects().length;

  function button(text: string, click: () => void, style = "") {
    const node = element("button", text, style);
    node.type = "button";
    node.onclick = event => {
      if (event.detail <= 1 && dialog.open && buttons.contains(node) && !node.disabled) click();
    };
    buttons.append(node);
    return node;
  }
  const run = button(t("▶ 运行", "▶ Run"), launch, "primary");
  const create = button(t("创建星链", "Create chain"), () => {
    if (!editing() || !draft?.creating || writing || composing) return;
    if (!editor!.read()) return;
    schedule(false, true);
  }, "primary");
  const drop = button(t("放弃草稿", "Discard draft"), discard, "danger-outline");
  const close = iconButton(button("", finish, "quiet icon"), "close", t("关闭编辑", "Close editor"));
  let beforeComposition = 0;
  dialog.addEventListener("compositionstart", event => {
    const field = event.target as HTMLElement;
    if (field.closest("dialog") !== dialog || field.closest(".choice-menu, :popover-open")) return;
    composing = true;
    beforeComposition = generation();
  });
  dialog.addEventListener("compositionend", () => {
    if (!composing) return;
    composing = false;
    if (editing() && generation() !== beforeComposition) schedule(true);
  });
  dialog.addEventListener("focusout", () => { if (!composing) edit.flush(); });
  dialog.onkeydown = event => {
    const target = event.target as HTMLElement;
    if (event.isComposing || event.keyCode === 229 || event.defaultPrevented || target.closest("dialog") !== dialog
        || target.closest(":popover-open") || document.querySelector(":popover-open, dialog:modal")) return;
    if (event.key === "Enter" && event.repeat && target instanceof HTMLButtonElement) event.preventDefault();
    if (!editor || !editing()) return;
    if (event.key === "Escape" && editor.escape()) {
      event.preventDefault();
      event.stopPropagation();
    } else if (event.key === "F2" && !event.repeat && !event.ctrlKey && !event.shiftKey && !event.altKey && !event.metaKey
        && !target.closest("input, textarea, select, [contenteditable]")) {
      event.preventDefault();
      rename();
    }
  };

  function rename() {
    if (!editing() || !draft) return;
    renameField.value = draft.graph.display_name;
    renameButton.hidden = true;
    renameField.hidden = false;
    renameField.focus();
    renameField.select();
  }
  function endRename() {
    renameField.hidden = true;
    renameButton.hidden = false;
  }
  renameButton.onclick = rename;
  renameField.oninput = () => {
    if (editing()) draft!.rename(renameField.value);
  };
  renameField.onblur = () => { endRename(); if (!composing) edit.flush(); };
  renameField.onkeydown = event => {
    if (event.isComposing || event.keyCode === 229 || event.defaultPrevented || event.repeat) return;
    if (event.key !== "Escape" && event.key !== "Enter") return;
    event.preventDefault();
    event.stopPropagation();
    if (!composing) edit.flush();
    endRename();
    renameButton.focus();
  };
  scopeChoice.onchange = () => {
    const next = scopeChoice.value as ProfileScope;
    if (editing() && draft?.creating && scope !== next) {
      const nextEdit = open(next);
      if (nextEdit.read() || !edit.discard()) {
        output.textContent = t("目标范围已有草稿或原稿无法移动。请先核对对应草稿。", "Check the draft in that scope before moving this one.");
      } else {
        edit = nextEdit;
        draft.setScope(next);
      }
    }
    scopeChoice.value = scope;
  };

  function pending(graph: WorkflowV1) {
    return options.pending(scope, graph) || graph.nodes.some(({ profile_ref: ref }) => ref
      && pendingTemplate({ workspace, kind: "profile", scope: ref.scope, id: ref.profile_id }));
  }

  function runProblem() {
    if (!session.allows("workflow_start")) return t("需要启动工作流的权限。", "Workflow launch permission required.");
    if (options.summary()?.shadowed_by) return t("此版本已被遮蔽。", "This version is overridden.");
    if (saved?.diagnostic) return t("请先修复星链异常。", "Resolve chain issues first.");
    if (pending(saved?.workflow ?? draft!.graph) || edit.blocked()) return t("请先核实待处理的写入。", "Verify pending writes first.");
    return "";
  }

  function reference(file: WorkflowGetResult): WorkflowRef {
    return { scope: file.scope, workflow_id: file.workflow.workflow_id, revision: file.revision };
  }

  async function effectiveVersion(file: WorkflowGetResult) {
    const active = await readLayer(file.workflow.workflow_id);
    if (active === "absent" || active.scope !== file.scope || active.revision !== file.revision) throw { code: "workflow_conflict" };
    return active;
  }

  async function launch() {
    if (!editing() || !visible() || !saved || writing || runProblem()) return;
    const file = saved;
    const token = ++epoch;
    const current = () => token === epoch && editing() && file === saved && visible() && !writing;
    run.disabled = true;
    try {
      const active = workspace && !session.worktreeCleaned ? await effectiveVersion(file) : file;
      if (!current() || runProblem()) return;
      if (active.diagnostic) return output.replaceChildren(diagnostic(active.diagnostic));
      // The existing launch form owns task input, final preflight and receipt locks.
      options.run(reference(active), active.workflow.display_name);
    } catch (error) {
      if (current()) output.replaceChildren(workflowProblem(error));
    } finally {
      if (editing()) editTitle();
    }
  }

  function editTitle() {
    const graph = draft!.graph;
    renameButton.textContent = graph.display_name || graph.workflow_id || t("未命名星链", "Untitled chain");
    renameButton.title = renameButton.textContent + t(" · 点击或按 F2 重命名", " · Click or press F2 to rename");
    layer.textContent = layers[scope];
    scopeChoice.hidden = !draft!.creating || !workspace;
    scopeChoice.value = scope;
    layer.hidden = !scopeChoice.hidden;
    renameButton.disabled = !editing();
    scopeChoice.disabled = !editing() || !!editor?.connecting;
    const unsaved = dirty();
    version.textContent = writing ? t("写入中…", "Writing…") : unsaved ?
      ack.mode === "persistent" && !edit.problem() ? t("草稿 · 未生效", "Draft · Not applied") : t("本窗草稿", "Window draft") : applied;
    version.classList.toggle("unsaved", unsaved);
    version.classList.toggle("sc-busy", writing);
    version.title = revision;
    run.hidden = !saved;
    run.textContent = unsaved ? t("▶ 运行生效版", "▶ Run applied version") : t("▶ 运行", "▶ Run");
    run.title = runProblem();
    run.disabled = writing || !editing() || !!run.title;
    create.hidden = !draft!.creating;
    create.disabled = writing || !editing() || !!editor?.connecting;
    drop.hidden = !edit.read() || writing;
  }

  function show() {
    if (!dialog.open || closed) return;
    const editingView = phase === "edit";
    dialog.classList.toggle("workflow-editing", editingView);
    body.hidden = editingView;
    if (editor) {
      editor.fields.hidden = !editingView;
      editor.fields.disabled = !editing();
    }
    buttons.replaceChildren();
    endRename();
    layer.hidden = scopeChoice.hidden = true;
    version.classList.remove("unsaved");
    version.classList.remove("sc-busy");
    if (editingView) {
      heading.replaceChildren(renameButton);
      buttons.append(run, create, drop, close);
      editTitle();
      return;
    }
    heading.textContent = phase === "done" ? applied : phase === "confirm" ? t("核对本次更改", "Review changes")
      : t("核对星链", "Review chain");
    version.textContent = layers[scope] + " · " + id;
    version.title = revision;
    identity.replaceChildren(element("dt", t("工作区", "Workspace")), element("dd", workspace || t("未打开项目", "No project open")),
      element("dt", t("物理层", "Storage scope")), element("dd", layers[scope]),
      element("dt", t("群星系统 ID", "Workflow ID")), element("dd", id),
      element("dt", t("基准版本", "Base version")), element("dd", edit.read()?.base ?? revision));
    warning.textContent = message;
    if (phase === "confirm") {
      const graph = draft?.graph ?? options.budget!;
      warning.textContent = options.budget
        ? t("仅更新沿用旧默认值的预算。已启动的实例、角色、模型和布局保持不变。",
          "Only limits matching the old defaults will change. Existing runs, roles, models and layout stay unchanged.")
        : impact(action, scope, saved?.workflow.state === "archived") +
          t(" 此版本可能遮蔽下层同名工作流。", " This version may override a lower-scope workflow with the same ID.");
      if (shadow) warning.textContent += "\n" + shadow;
      if (saved && !sameExecution(saved.workflow, graph)) warning.textContent += t(
        " 图结构、人工门、次数上限、角色绑定或指定模型已变化。清除指定模型后将使用角色设置或自动选模。",
        " Graph structure, human gates, limits, role assignments or models changed. Clearing an explicit model uses the role setting or automatic selection.");
      comparison.replaceChildren(describe({ scope, revision, workflow: graph }).body);
      button(editor ? t("继续编辑", "Continue editing") : t("取消", "Cancel"), back);
      const version = generation();
      button(options.budget ? t("确认更新预算", "Confirm budget update") : t("确认生效", "Confirm changes"), () => {
        if (!available() || generation() !== version || writing) return;
        schedule(false, true, true);
      }, "warning").disabled = writing || !available();
      return;
    }
    button(t("返回目录", "Back to catalog"), finish);
    if (phase === "unknown") {
      const ticket = edit.read()?.receipt;
      if (ticket) warning.textContent = [unknownWrite, ticket.request_id].join(" · ");
      button(t("核实原回执", "Check original receipt"), verifyReceipt).disabled = verifying || !readable() || !session.allows("get_command_receipt");
    } else if (phase === "review") {
      button(t("重读原目标", "Reload original target"), compare).disabled = verifying || !readable();
      if (latest && draft && latest.workflow.state === draft.graph.state) {
        if (occupiedDraft()) warning.textContent += " " + occupiedMessage;
        else button(t("保留草稿，改用此版本编辑", "Keep draft and edit this version"), retain);
      }
      if (action === "create") button(t("保留草稿，另选 ID", "Keep draft and choose another ID"), () => {
        if (verifying || !available()) return;
        latest = undefined;
        phase = "edit";
        comparison.replaceChildren();
        show();
        editor!.focus();
      });
      button(t("放弃草稿", "Discard draft"), discard, "danger-outline");
    }
  }

  function discard() {
    if (!edit.discard()) return;
    finish();
  }
  function finish() {
    if (closed) return;
    edit.flush();
    closed = true;
    ++epoch;
    editor?.close();
    draft?.close();
    dialog.close();
    dialog.remove();
    options.finish(phase === "done" || phase === "review" || phase === "unknown", scope);
  }
  function back() {
    if (phase === "confirm" && editor && !writing) {
      phase = "edit";
      comparison.replaceChildren();
      show();
      editor.focus();
    } else finish();
  }
  dialog.oncancel = event => {
    event.preventDefault();
    if (!editing() || !editor?.escape()) back();
  };

  function locate(target: WorkflowLocation) {
    return editing() && editor!.locate(target);
  }
  function diagnostic(issue: WorkflowDiagnostic) {
    const text = diagnosticText(issue);
    if (!resolveWorkflowLocation(draft!.graph, issue)) {
      return element("p", text + t("。标识缺失或重复，无法唯一定位。", ". Cannot locate a unique target because the ID is missing or duplicated."), "workflow-issue");
    }
    const go = element("button", text + t(" · 定位", " · Locate"), "workflow-issue");
    const generation = draft!.generation();
    go.onclick = () => {
      if (draft!.current(generation) && !locate(issue)) go.title = t("请先确认或取消连线，再核对图中字段。", "Confirm or cancel the edge changes before checking the graph fields.");
    };
    return go;
  }

  function popup(caption: string, content: HTMLElement) {
    const sheet = element("dialog", "", "workflow-sheet");
    sheet.setAttribute("aria-label", caption);
    const bar = element("header", "", "line");
    const close = iconButton(element("button", "", "quiet icon"), "close", t("关闭", "Close"));
    close.onclick = () => sheet.close();
    bar.append(element("h3", caption), close);
    sheet.append(bar, content);
    sheet.onclose = () => sheet.remove();
    dialog.append(sheet);
    sheet.showModal();
    return sheet;
  }

  function details() {
    if (!editing() || !editor || !draft) return;
    const summary = options.summary();
    const file = saved ?? { scope, revision, workflow: draft.graph };
    const detail = summary && summary.revision === file.revision && summary.scope === scope
        && summary.workflow_id === file.workflow.workflow_id ? workflowDetail(file, summary) : describe(file);
    if (changed()) detail.hint.textContent = saved ? t("显示已生效版本，不含草稿更改。", "Showing the applied revision. Draft changes are excluded.")
      : t("尚未创建，以下为当前草稿。", "Showing the draft before creation.");
    popup(t("来源和版本", "Source and revision"), detail.body);
  }

  // Run Core preflight only on an effective, saved version. Typing, switching
  // drafts or losing the write grant retires both the report and its actions.
  async function preflight(manual = false) {
    if (!editor || !editing() || editor.connecting) return;
    if (manual && !editor.read()) return;
    const retry = () => void preflight(true);
    if (!workspace || !saved || dirty()) {
      if (manual) editor.status(!workspace ? t("草稿检查通过 · 打开项目后可预检", "Draft valid · Open a project for preflight")
        : t("草稿检查通过 · 生效后可预检", "Draft valid · Preflight available when applied"), retry);
      return;
    }
    const file = saved;
    const token = ++epoch;
    const current = () => token === epoch && file === saved && editing();
    const issue = (d: WorkflowDiagnostic) => editor.status(diagnosticText(d), () => {
      if (!locate(d)) output.replaceChildren(diagnostic(d));
    }, true);
    if (!manual && file.diagnostic) return issue(file.diagnostic);
    editor.status(t("预检中…", "Checking…"), retry);
    try {
      const active = await effectiveVersion(file);
      if (!current()) return;
      if (active.diagnostic) return issue(active.diagnostic);
      const result = await savedPreflight(session, { ack: grant.ack, current }, workspace, active);
      if (!current()) return;
      function report() {
        if (!editing() || !visible() || file !== saved || dirty() || editor!.connecting || document.querySelector("dialog:modal")) return;
        const sheet = popup(t("逐节点预检", "Node preflight"), workflowReport(result, active.workflow, target => {
          sheet.close();
          return locate(target);
        }));
      }
      const first = result.nodes.find(node => node.state === "blocked") ?? result.nodes.find(node => node.state === "conditional");
      if (first) {
        const prefix = first.state === "blocked" ? t("预检阻塞", "Blocked") : t("有条件通过", "Conditional");
        editor.status(prefix + " · " + first.node_id + t(" · 定位", " · Locate"),
          () => locate({ node_id: first.node_id, field: preflightField(first.reason) }), true);
      } else editor.status(t("✓ 预检通过", "✓ Preflight passed"), report);
      if (manual) report();
    } catch (error) {
      if (!current()) return;
      const explain = () => output.replaceChildren(workflowProblem(error, diagnostic));
      const conflict = (error as BridgeError).code === "workflow_conflict";
      editor.status(conflict ? t("此版本未生效 · 查看原因", "Revision not effective · Details")
        : t("未能预检 · 查看原因", "Preflight unavailable · Details"), explain, true);
      if (manual) explain();
    }
  }

  draft?.onChange(change => {
    scope = draft.scope;
    ++epoch;
    if (!editing()) return;
    schedule(change === "text");
  });

  function feedback() {
    if (closed || phase !== "edit") return;
    const pending = edit.read();
    output.textContent = [pending?.reason ?? edit.problem(), pending?.missing && ack.mode === "persistent" && privateDraft].filter(Boolean).join(" ");
    editTitle();
  }

  function schedule(text: boolean, explicit = false, approved = false) {
    const raw = draft?.snapshot() ?? { graph: options.budget!, attempts: String(options.budget!.limits.max_total_attempts),
      followName: false, picks: [] };
    const { graph } = raw;
    id = graph.workflow_id;
    const key = target(scope, id);
    if (action === "create") edit.setResource(resourceKey(key));
    if (draft && !draft.creating && !draft.dirty() && !draft.edge && !writing && !edit.read()?.receipt && !approved) {
      edit.discard();
      return feedback();
    }
    const { safe, missing } = safeFields(graphFields(raw));
    const reason = composing ? t("输入尚未完成。", "Composition in progress.")
      : action === "create" && copy && id === sourceId ? t("请为副本使用其他星链 ID。", "Choose a different chain ID for the copy.")
      : explicit && occupiedDraft() ? occupiedMessage
      : editor?.problemText()
      || (pending(graph) || edit.blocked() && !writing ? unknownWrite
        : action === "create" && !explicit ? t("草稿已保留，点击创建后生效。", "Draft retained. Create the chain to apply it.") : "");
    const picks = graph.nodes.flatMap((node, index) => {
      const pick = raw.picks[index];
      return pick?.driver ? [{ kind: node.kind, pick }] : [];
    });
    const version = generation();
    const sessionGeneration = session.generation;
    const owner = edit;
    const connection = () => session.connection.status === "connected" && session.connection.negotiated === ack
      && ack.instance_id === instance && session.allows("workflow_get");
    edit.change(raw, safe, { missing, immediate: !text, reason, ...(!reason && {
      run: async (ctx: EditContext) => {
        const current = () => ctx.current() && connection() && session.allows("workflow_save")
          && session.workspace === workspace && session.generation === sessionGeneration && ctx.base === revision && scope === key.scope
          && !pending(graph) && (!explicit && closed || available() && generation() === version);
        let ticket: GetCommandReceiptParams | undefined;
        writing = true;
        if (editor && action === "create") editor.fields.disabled = true;
        if (phase === "confirm") show();
        else feedback();
        try {
          if (!current()) return ctx.fail(interrupted);
          if (copy && action === "create") {
            const existing = await readLayer(key.id, key.scope);
            if (!current()) return ctx.fail(interrupted);
            if (existing !== "absent") return ctx.fail(t("该星链 ID 已被占用，请为副本换一个 ID。", "This ID is in use. Choose another ID for the copy."));
          }
          if (picks.length && !await verifyWorkflowModels(ack, "saved", current, picks)) {
            return ctx.fail(t("节点模型、后端或权限已变化，请重新选择节点模型。", "The node model, driver or permissions changed. Reselect the node model."));
          }
          if (!options.budget && scope !== "global" && graph.state === "active") {
            const currentShadow = await overrides(key);
            if (!current()) return ctx.fail(interrupted);
            if (approved ? shadow !== currentShadow : currentShadow) {
              shadow = currentShadow;
              ctx.fail(t("待确认遮蔽影响。", "Review the override before applying."));
              if (!closed && available()) {
                phase = "confirm";
                show();
              }
              return;
            }
          }
          if (!current()) return ctx.fail(interrupted);
          const layer = !workspace && scope === "global" ? { scope } as const : { workspace, scope };
          const receipt = await workflow_save({ ack, current, remember(params) { ctx.remember(params); ticket = params; },
            params: { ...layer, expected_revision: ctx.base, workflow_id: key.id, workflow: graph } });
          if (!connection()) return ctx.unknown(unknownWrite);
          const file = await readBack(key, receipt);
          if (!connection()) return ctx.unknown(unknownWrite);
          if (file === "conflict") return changedAfterWrite(ctx);
          if (file === "absent" || !("workflow" in file)) return ctx.unknown(unknownWrite);
          complete(ctx, file, graph);
        } catch (error) {
          const failure = error as BridgeError;
          if (!refused(ticket, failure)) return ctx.unknown(unknownWrite);
          if (failure.code === "workflow_conflict" && action !== "create") {
            ctx.fail(conflict);
            if (!closed) {
              message = conflict;
              phase = "review";
              comparison.replaceChildren(describe({ scope, revision, workflow: draft?.graph ?? graph }).body);
              show();
            }
          } else {
            const explanation = failure.code === "workflow_conflict" ? t("此 ID 已有文件，请改用其他 ID。", "This ID is in use. Choose another ID.")
              : failure.code === "write_not_submitted" ? interrupted : workflowProblem(failure).textContent!;
            ctx.fail(explanation);
            if (phase === "confirm" && editor) { phase = "edit"; show(); }
            if (failure.diagnostic && !closed && generation() === version) {
              editor?.status(diagnosticText(failure.diagnostic), () => locate(failure.diagnostic!), true);
            }
          }
        } finally {
          writing = false;
          if (!closed) {
            if (owner.read()?.receipt) {
              phase = "unknown";
              comparison.replaceChildren();
              show();
            } else if (phase === "edit") {
              if (editor) editor.fields.disabled = !editing();
              feedback();
              if (!dirty()) void preflight();
            } else show();
          }
        }
      },
    }) });
    feedback();
  }

  function changedAfterWrite(ctx: EditContext) {
    pauseConflict(ctx, edit);
    latest = undefined;
    message = completedConflict;
    phase = "review";
    comparison.replaceChildren(describe({ scope, revision, workflow: draft?.graph ?? options.budget! }).body);
  }

  function complete(ctx: EditContext, file: WorkflowGetResult, snapshot: WorkflowV1) {
    ctx.applied(file.revision);
    revision = file.revision;
    saved = file;
    if (closed) return;
    const created = action === "create";
    action = "save";
    if (created) edit = open(scope);
    if (available()) options.written(file);
    if (draft && editor) {
      draft.savedVersion(snapshot);
      editor.saved();
      if (phase !== "edit") {
        phase = "edit";
        comparison.replaceChildren();
        show();
      }
    } else {
      phase = "done";
      message = t("预算已生效。", "Budget updated.");
      const detail = describe(file);
      comparison.replaceChildren(detail.body);
      if (available() && workspace && !file.diagnostic) savedActions(file, detail, epoch);
      show();
    }
  }

  function verifyReceipt() {
    const pending = edit.read();
    const ticket = pending?.receipt;
    if (!ticket || verifying || !readable() || !session.allows("get_command_receipt")) return;
    const { connection: owner, generation } = session;
    const current = () => session.connection === owner && generation === session.generation && readable() && session.allows("get_command_receipt");
    const key = target(scope, id);
    edit.verify(async ctx => {
      verifying = true;
      show();
      try {
        if (!current() || ctx.base !== pending.base || ctx.generation !== pending.generation) return ctx.unknown(unknownWrite);
        const result = await originalReceipt(ticket, key, "rename" in pending.raw ? "active" : pending.raw.graph.state);
        if (!current() || !result) return ctx.unknown(unknownWrite);
        if (result.error) {
          ctx.fail(t("原写入已被拒绝。", "Original write rejected.") + " · " + result.error);
          phase = draft ? "edit" : "confirm";
          return;
        }
        const file = await readBack(key, result.receipt!);
        if (!current()) return ctx.unknown(unknownWrite);
        if (file === "conflict") return changedAfterWrite(ctx);
        if (file === "absent" || !("workflow" in file)) return ctx.unknown(unknownWrite);
        complete(ctx, file, file.workflow);
      } catch {
        ctx.unknown(unknownWrite);
      } finally {
        verifying = false;
        show();
        feedback();
      }
    });
  }

  function readable() {
    return ownsResource(workspace, scope, session.workspace) && session.allows("workflow_get");
  }

  async function readLayer(workflow_id: string, layer?: ProfileScope): Promise<FileVersion> {
    const params: WorkflowGetParams = !workspace && layer === "global" ? { scope: layer, workflow_id }
      : layer ? { workspace, scope: layer, workflow_id } : { workspace, workflow_id };
    try {
      const result = await workflow_get({ params });
      if (result.workflow.workflow_id !== workflow_id || (layer ? result.scope !== layer : result.workflow.state !== "active")
          || !/^[0-9a-f]{64}$/.test(result.revision)) throw { code: "protocol_error" };
      return result;
    } catch (error) {
      if ((error as BridgeError)?.code === "not_found") return "absent";
      throw error;
    }
  }

  function savedActions(file: WorkflowGetResult, detail: ReturnType<typeof workflowDetail>, token: number) {
    const ref = { scope: file.scope, workflow_id: file.workflow.workflow_id, revision: file.revision };
    const { ack } = grant;
    const current = () => phase === "done" && token === epoch && available() && readable()
      && grant.ack === ack && detail.body.isConnected;
    async function effective() {
      const active = await readLayer(ref.workflow_id);
      if (!current() || active === "absent" || active.scope !== ref.scope || active.revision !== ref.revision) {
        throw { code: "workflow_conflict" };
      }
      return active;
    }
    const locate = (target: WorkflowLocation) => current() && detail.locate(target);
    if (ack.capabilities.includes("workflows")) {
      const check = element("button", t("预检", "Preflight"), "primary");
      check.onclick = async event => {
        if (event.detail > 1 || check.disabled || !current()) return;
        check.disabled = true;
        check.classList.add("sc-busy");
        detail.output.textContent = t("正在预检已生效版本…", "Checking the applied version…");
        try {
          const active = await effective();
          const report = await savedPreflight(session, { ack, current }, workspace, active);
          if (current()) detail.output.replaceChildren(workflowReport(report, active.workflow, locate));
        } catch (error) {
          if (current()) detail.output.replaceChildren(workflowProblem(error));
        } finally {
          check.classList.remove("sc-busy");
          check.disabled = false;
        }
      };
      detail.actions.append(check);
    }
    mountSavedRun(session, { workspace, scope: undefined, ref, saved: file, current, effective, locate }, detail.actions, () => {
      finish();
      panel.closest("dialog")?.requestClose();
    });
  }

  async function compare() {
    if (verifying || !readable() || phase !== "review") return;
    const token = ++epoch;
    const owner = session.connection;
    verifying = true;
    latest = undefined;
    show();
    try {
      const file = await readLayer(id, scope);
      if (token !== epoch || owner !== session.connection || !readable()) return;
      comparison.replaceChildren();
      if (file === "absent") comparison.append(element("p", t("原文件已移除，不能覆盖。", "The file was removed and cannot be overwritten.")));
      else {
        latest = file;
        comparison.append(element("h3", t("当前文件", "Current file")), describe(file).body);
        if (file.workflow.state !== (draft?.graph ?? options.budget!).state) comparison.append(element("p",
          t("启用状态已变化，请返回目录重新选择。", "Activation state changed. Select the workflow again.")));
      }
      comparison.append(element("h3", t("保留的草稿", "Retained draft")),
        describe({ scope, revision, workflow: draft?.graph ?? options.budget! }).body);
    } catch (error) {
      if (token === epoch) comparison.prepend(workflowProblem(error));
    } finally {
      verifying = false;
      show();
    }
  }

  function retain() {
    if (!draft || !latest || !available() || occupiedDraft() || !edit.discard()) return;
    revision = latest.revision;
    saved = latest;
    action = "save";
    const source = saved.workflow.workflow_preset;
    if (source === undefined) delete draft.graph.workflow_preset;
    else draft.graph.workflow_preset = source;
    draft.savedVersion(saved.workflow);
    editor!.saved();
    edit = open(scope);
    const raw = draft.snapshot();
    const { safe, missing } = safeFields(graphFields(raw));
    edit.change(raw, safe, { missing, reason: t("已保留草稿，继续编辑后将整份替换核对的版本。", "Draft kept. The next edit replaces the reviewed version.") });
    phase = "edit";
    ++epoch;
    comparison.replaceChildren();
    show();
    feedback();
    editor!.refreshModel();
    editor!.focus();
  }

  function update() {
    ++epoch;
    dialog.querySelector<HTMLDialogElement>("dialog[open]")?.requestClose();
    if (!available()) finish();
    else refresh();
  }
  function leave(next: () => void) {
    finish();
    next();
  }
  function resume() {
    if (closed || panel.hidden || dialog.open) return;
    dialog.show();
    show();
    refresh();
  }
  function refresh() {
    if (!editor || !editing() || !visible()) return;
    feedback();
    editor.refreshModel();
    void preflight();
  }
  if (stored?.receipt) phase = "unknown";
  else if (stored && (stored.base !== revision || stored.reason === completedConflict)) {
    phase = "review";
    message = stored.reason === completedConflict ? completedConflict : conflict;
  } else if (options.budget) phase = "confirm";
  dialog.show();
  show();
  if (editor && editing()) {
    feedback();
    if (draft!.creating) rename();
    else editor.focus();
    void preflight();
  }
  function reselect(row: WorkflowSummary, source: boolean) {
    if (!editor || !editing() || !saved || scope !== row.scope || id !== row.workflow_id || revision !== row.revision) return false;
    if (source) details();
    else editor.focus();
    return true;
  }
  return { resume, refresh, update, leave, reselect };
}
