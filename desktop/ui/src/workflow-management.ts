import { t, locale } from "./i18n";
import { workflow_archive, workflow_delete, workflow_get, workflow_save, type WriteGuard } from "./bridge";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type {
  BridgeError, ProfileScope, WorkflowArchiveParams, WorkflowDiagnostic, WorkflowGetParams, WorkflowGetResult,
  WorkflowV1, WorkflowWriteReceipt,
} from "./types";
import { workflowDetail } from "./workflow-detail";
import { diagnosticText, resolveWorkflowLocation, workflowProblem, workflowReport, type WorkflowLocation } from "./workflow-diagnostics";
import { validBusinessId } from "./business-id";
import { createWorkflowDraft } from "./workflow-draft";
import { createWorkflowGraphEditor } from "./workflow-graph-editor";
import { verifyWorkflowModels } from "./workflow-model-choice";
import { mountSavedRun, startPreflight } from "./workflow-start";
import "./workflow-management.css";

const labels = { create: t("新建", "Create"), save: t("保存", "Save"), archive: t("归档", "Archive"), restore: t("恢复", "Restore"), delete: t("永久删除", "Delete permanently") };
const layers = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };
export type WorkflowAction = keyof typeof labels;
export type WorkflowCheck = (
  current: () => boolean, output: HTMLElement, locate: (target: WorkflowLocation) => boolean,
  diagnostic: (issue: WorkflowDiagnostic) => HTMLElement, expired?: (error: unknown) => void,
) => Promise<void>;

interface Management {
  panel: HTMLElement;
  session: ThreadSession;
  workspace: string;
  scope: ProfileScope;
  action: WorkflowAction;
  saved: WorkflowGetResult | undefined;
  budget?: WorkflowV1;
  check: WorkflowCheck | undefined;
  authorize(): WriteGuard | undefined;
  suspend(text: string, focus: boolean): void;
  finish(reload: boolean, scope: ProfileScope): void;
}

function impact(action: WorkflowAction, scope: ProfileScope, archived: boolean) {
  const lower = scope === "global" ? "" : t("下层同 ID 的活动图可能重新生效，须重新选择。",
    " An active workflow with the same ID in a lower scope may take effect again. Select it again to use it.");
  const shadow = scope === "global" ? t("上层同 ID 的活动图仍优先。",
    " An active workflow with the same ID in a higher scope still takes precedence.") : t("可能遮蔽下层同 ID 的活动图。", " This may override an active workflow with the same ID in a lower scope.");
  switch (action) {
    case "archive": return t("只撤下此层群星系统，保留文件供恢复。",
      "This removes the workflow from use in this scope and keeps the file for restoration.") + lower;
    case "delete": return t("永久删除此层的群星系统文件，无法撤销。",
      "This permanently deletes the workflow file in this scope. You cannot undo this action.") + lower;
    case "restore": return t("重新启用此归档版本。", "This reactivates the archived version.") + shadow;
    case "create": return t("仅在此层没有同 ID 文件时新建。", "Creates a workflow only if this scope has no file with the same ID.") + shadow;
    case "save": return archived ? t("整份替换此层群星系统，保存后仍为归档状态。",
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

type Phase = "edit" | "confirm" | "writing" | "review" | "unknown" | "done";
type FileVersion = WorkflowGetResult | "absent";

// One dialog owns the original physical target, including while a request is
// suspended. Never reconstruct the editor from a receipt or a directory row.
export function openWorkflowManagement(options: Management) {
  const { panel, session, workspace, action, saved } = options;
  let scope = options.scope;
  let grant = options.authorize()!;
  let check = options.check;
  const name = labels[action];
  const dialog = element("dialog", "", "workflow-management");
  const header = element("header", "", "line");
  const title = element("div");
  const heading = element("h2");
  heading.id = "workflow-operation-title";
  dialog.setAttribute("aria-labelledby", heading.id);
  const version = element("span", "", "workflow-muted");
  title.append(heading, version);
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
  let discard = false;
  let viewing = false;
  let epoch = 0;
  let revision = saved?.revision ?? "absent";
  let id = saved?.workflow.workflow_id ?? "";
  let occupied: { id: string; scope: ProfileScope } | undefined;
  let proposal: { generation: number; workflow: WorkflowV1 | undefined } | undefined;
  let receipt: WorkflowWriteReceipt | undefined;
  let reviewView: ReturnType<typeof workflowDetail> | undefined;
  let latest: { file: FileVersion; grant: WriteGuard | undefined } | undefined;
  let verifying = false;
  let message = "";
  const available = () => dialog.open && grant.current();
  const editing = () => phase === "edit" && !discard && available();
  const draft = !options.budget && (action === "save" || action === "create") ? createWorkflowDraft(scope, saved?.workflow) : undefined;
  const editor = draft && createWorkflowGraphEditor(draft, session, editing);
  if (editor) dialog.append(editor.fields);
  const generation = () => draft?.generation() ?? 0;
  const changed = () => !!draft && (draft.creating || draft.dirty() || revision !== saved?.revision);
  const unnamed = () => phase === "review" && action === "create" && !validBusinessId(id);
  let preview: HTMLButtonElement | undefined;

  // Unsubmitted, unnamed creations have no file to read. All other drafts
  // require a fresh physical read, even if the old and new Core IDs match.
  function retention() {
    if (!draft || (phase !== "review" && phase !== "unknown") || verifying || draft.graph.workflow_id !== id) return;
    if (unnamed()) return options.authorize();
    if (!latest?.grant?.current() || !readable()) return;
    if (saved && (latest.file === "absent" || latest.file.workflow.state !== saved.workflow.state)) return;
    return latest.grant;
  }

  function button(text: string, click: () => void, style = "") {
    const node = element("button", text, style);
    node.type = "button";
    node.onclick = event => {
      if (event.detail <= 1 && dialog.open && buttons.contains(node) && !node.disabled) click();
    };
    buttons.append(node);
    return node;
  }
  dialog.onkeydown = event => {
    if (event.key === "Enter" && event.repeat && event.target instanceof HTMLButtonElement) event.preventDefault();
  };

  function editTitle() {
    const graph = draft!.graph;
    heading.textContent = heading.title = graph.display_name || graph.workflow_id || t("新群星系统", "New workflow");
    const dirty = changed();
    version.textContent = [layers[scope], revision === "absent" ? t("新建", "Create") : revision.slice(0, 12),
      graph.state === "archived" ? t("已归档", "Archived") : "", dirty ? t("未保存", "Unsaved") : ""].filter(Boolean).join(" · ");
    version.title = revision;
    if (preview) {
      preview.disabled = dirty || !editing();
      preview.removeAttribute("aria-disabled");
      preview.title = dirty ? t("请先保存，再预检有效版本。", "Save first to check the effective version.") : t("预检已保存的有效版本", "Run preflight on the saved effective version");
    }
  }

  function show() {
    const edit = phase === "edit" && !discard;
    dialog.classList.toggle("workflow-discard", discard);
    body.hidden = edit || viewing;
    output.hidden = discard;
    if (editor) {
      editor.fields.hidden = !edit && !viewing;
      editor.fields.disabled = !editing();
    }
    buttons.replaceChildren();
    preview = undefined;
    if (viewing) {
      button(t("返回核实", "Back to verification"), back);
      editTitle();
      version.textContent += t(" · 只读", " · Read-only");
      return;
    }
    if (edit) {
      button(t("返回", "Back"), back, "quiet");
      button(t("暂存草稿", "Keep draft"), () => {
        id = draft!.graph.workflow_id;
        message = t("草稿保存在本窗口。点击「查看操作」继续编辑，启用前需通过完整校验。",
          "Draft kept in this window. View action to continue editing. Activation requires full validation.");
        suspend();
      }, "quiet");
      if (check) preview = button(t("预检", "Preflight"), preflight);
      button(action === "save" ? name : name + "…", prepare, "primary").disabled = !editing();
      editTitle();
      return;
    }
    const reviewing = phase === "review" || phase === "unknown" || phase === "done";
    heading.textContent = discard ? t("放弃未保存的群星系统？", "Discard the unsaved workflow?") : phase === "writing" ? t("正在", "In progress · ") + name + "…"
      : phase === "done" && receipt ? t("操作完成", "Update complete")
      : reviewing ? t("核对群星系统", "Review workflow")
      : locale === "zh-CN" ? `确认${name}群星系统？` : `Confirm workflow action · ${name}`;
    heading.title = heading.textContent;
    const shownId = discard ? draft!.graph.workflow_id : id;
    version.textContent = `${layers[scope]} · ${shownId || t("未命名", "Untitled")}`;
    version.title = revision;
    if (phase === "done" && receipt) {
      version.textContent += " · " + receipt.revision.slice(0, 12);
      version.title = receipt.revision;
    }
    identity.replaceChildren(element("dt", t("工作区", "Workspace")), element("dd", workspace || t("未打开项目", "No project open")),
      element("dt", t("物理层", "Storage scope")), element("dd", layers[scope]), element("dt", t("群星系统 ID", "Workflow ID")), element("dd", shownId || t("未填写", "Not entered")),
      element("dt", t("基准版本", "Base version")), element("dd", revision));
    if (phase === "unknown" || receipt) identity.append(element("dt", t("原 Core 实例", "Original Core instance")), element("dd", grant.ack.instance_id));
    if (receipt) identity.append(element("dt", t("回执版本", "Confirmed version")), element("dd", receipt.revision));
    warning.textContent = discard ? t("未保存的群星系统及未确认的连线将丢失。", "The unsaved workflow and any unconfirmed edge changes will be lost.")
      : reviewing || phase === "writing" ? message : impact(action, scope, saved?.workflow.state === "archived");
    if (phase === "confirm" && !discard) {
      if (options.budget) warning.textContent = t("仅更新沿用旧默认值的预算。请核对下方节点重试、返工和总尝试上限。角色、模型和布局保持不变，已启动的实例不受影响。",
        "Only limits matching the old defaults will change. Review retries, reworks and total attempts below. Roles, models, layout and existing runs stay unchanged.");
      if (scope === "project" && proposal?.workflow) warning.textContent += t(" 项目群星系统可随 Git 分享，请勿写入凭据或宿主配置。",
        " Project workflows can be shared via Git. Omit credentials and host settings.");
      if (action === "save" && scope !== "global" && proposal?.workflow?.state === "active") {
        warning.textContent += t(" 此版本可能遮蔽下层同名工作流。", " This version may override a lower-scope workflow with the same ID.");
      }
      if (!options.budget && saved && proposal?.workflow && !sameExecution(saved.workflow, proposal.workflow)) {
        warning.textContent += t(" 图结构、人工门、次数上限、角色绑定或指定模型已变化。清除指定模型后将使用角色设置或自动选模。",
          " Graph structure, human gates, limits, role assignments or models changed. Clearing an explicit model uses the role setting or automatic selection.");
      }
      if (proposal?.workflow) warning.textContent += t(" 下方为待提交的图，所列版本为写入前的基准。",
        " The graph below will be submitted. The version shown is the base version before the update.");
    }
    comparison.hidden = discard;
    if (discard) {
      if (retention()) button(t("保留草稿，继续编辑", "Keep draft and continue editing"), retain);
      else button(phase === "edit" ? t("保留草稿", "Keep draft") : t("取消放弃", "Keep editing"), back);
      button(t("放弃草稿并返回", "Discard draft and go back"), finish, "danger");
    } else if (phase === "writing") {
      button(t("暂时收起", "Hide for now"), suspend);
    } else if (reviewing) {
      if (!receipt && !comparison.childElementCount) {
        const workflow = draft?.graph ?? saved!.workflow;
        comparison.append(element("h3", draft ? t("保留的草稿 · 基准版本", "Retained draft · Base version") : t("原版本", "Original version")),
          describe({ scope, revision, workflow }).body);
      }
      if (phase === "unknown" || draft && !receipt) button(t("暂时收起", "Hide for now"), suspend);
      if (phase !== "unknown" || latest) button(phase === "unknown" ? t("已核实，返回目录", "Verified · Back to catalog") : t("返回目录", "Back to catalog"), back);
      if (draft && !receipt) {
        button(t("查看草稿", "View draft"), () => {
          viewing = true;
          show();
          focusStart();
        }).disabled = verifying;
      }
      if (!unnamed()) {
        button(verifying ? t("正在重读…", "Reloading…") : t("重读原目标", "Reload original target"), verify).disabled = verifying || !readable();
        if (!readable()) warning.textContent += t(" 请回到原工作区，连接支持读取群星系统的 Core 后核实。",
          " Return to the original workspace and connect to a Core that can read workflows to verify the result.");
      }
      if (draft && !receipt && !options.authorize()) warning.textContent += t(" 继续编辑需要原工作区的管理权限。",
        " You need management access to the original workspace to continue editing.");
      if (saved && !receipt && latest && (latest.file === "absent" || latest.file.workflow.state !== saved.workflow.state)) {
        warning.textContent += t(" 原文件已移除或启用状态已变化，不能直接覆盖。",
          " The original file was removed or its activation status changed. You cannot overwrite it directly.");
      }
      if (retention()) {
        button(saved ? t("保留草稿，改用此版本编辑", "Keep draft and edit this version") : latest && latest.file !== "absent"
          ? t("保留草稿，修改 ID", "Keep draft and change ID") : t("保留草稿，继续编辑", "Keep draft and continue editing"), retain);
      }
    } else {
      button(editor ? t("继续编辑", "Continue editing") : t("取消", "Cancel"), back);
      button(t("确认", "Confirm · ") + name, submit, action === "delete" ? "danger" : action === "save" ? "warning" : "primary").disabled = !available();
    }
  }

  function focusStart() {
    body.scrollTop = 0;
    buttons.querySelector("button")!.focus();
  }

  function finish() {
    ++epoch;
    editor?.close();
    draft?.close();
    dialog.close();
    dialog.remove();
    options.finish(phase === "done" || phase === "review" || phase === "unknown"
      || !!saved && revision !== saved.revision, scope);
  }

  function notify(focus: boolean) {
    options.suspend(`${workspace || t("未打开项目", "No project open")} · ${layers[scope]} · ${id} · ${name}　${message}`, focus);
  }
  function suspend() {
    ++epoch;
    verifying = false;
    latest = undefined;
    if (phase !== "writing") comparison.replaceChildren();
    dialog.close();
    notify(true);
  }

  function back() {
    if (viewing) viewing = false;
    else if (discard) discard = false;
    else if (phase === "writing" || phase === "unknown" && !latest) return suspend();
    else if (phase === "confirm" && editor) {
      phase = "edit";
      proposal = undefined;
      comparison.replaceChildren();
    } else if (editor && (!receipt || proposal?.generation !== generation())
        && (generation() || changed() || editor.fields.querySelector(".workflow-link-form:not([hidden])"))) {
      discard = true;
    } else return finish();
    ++epoch;
    verifying = false;
    show();
    if (editing()) {
      editor!.refreshModel();
      editor!.focus();
    }
    else focusStart();
  }
  dialog.oncancel = event => {
    event.preventDefault();
    if (phase === "unknown" && !discard && !viewing) suspend();
    else back();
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

  async function preflight() {
    if (!check || preview!.ariaDisabled === "true" || !editing() || changed() || !editor!.read()) return;
    const token = ++epoch;
    const current = () => token === epoch && editing();
    preview!.ariaDisabled = "true";
    await check(current, output, locate, diagnostic);
    if (current()) editTitle();
  }

  draft?.onChange(() => {
    scope = draft.scope;
    ++epoch;
    output.replaceChildren();
    if (phase === "confirm") {
      proposal = undefined;
      phase = "edit";
      show();
    } else if (phase === "edit") editTitle();
  });

  function prepare() {
    if (!editing()) return;
    // read() also refuses an unfinished edge form, even if the underlying
    // graph is still byte-for-byte identical to the saved version.
    const workflow = editor ? editor.read() : action === "restore"
      ? { ...structuredClone(saved!.workflow), state: "active" as const } : options.budget;
    if (editor && !workflow) return;
    if (workflow && occupied?.scope === scope && workflow.workflow_id === occupied.id) {
      output.textContent = t("此 ID 已有文件，请改用其他 ID 新建。",
        "A file with this ID already exists. Use a different ID to create the workflow.");
      editor!.locate({ field: "workflow_id" });
      return;
    }
    id = saved?.workflow.workflow_id ?? workflow!.workflow_id;
    proposal = { generation: generation(), workflow };
    phase = "confirm";
    ++epoch;
    output.replaceChildren();
    const graph = workflow ?? saved!.workflow;
    reviewView = describe({ scope, revision, workflow: graph });
    comparison.replaceChildren(reviewView.body);
    if (editor && action === "save" && saved && workflow && scope === saved.scope && revision === saved.revision
        && saved.workflow.state === workflow.state && sameExecution(saved.workflow, workflow)) {
      return void submit(true);
    }
    show();
    focusStart();
  }

  async function submit(direct = false) {
    if (!available() || phase !== "confirm" || !proposal || discard || generation() !== proposal.generation) return;
    const confirmed = proposal;
    const { ack } = grant;
    const token = ++epoch;
    const params: WorkflowArchiveParams = !workspace && scope === "global"
      ? { scope, workflow_id: id, expected_revision: revision }
      : { workspace, scope, workflow_id: id, expected_revision: revision };
    const current = () => available() && grant.ack === ack && token === epoch && phase === "writing" && proposal === confirmed
      && generation() === confirmed.generation && scope === params.scope && id === params.workflow_id && revision === params.expected_revision;
    phase = "writing";
    message = locale === "zh-CN" ? `正在等待${name}回执…` : `Waiting for confirmation · ${name}…`;
    output.replaceChildren();
    show();
    body.focus();
    try {
      if (direct && scope !== "global" && confirmed.workflow?.state === "active") {
        const lower: ProfileScope[] = scope === "project" ? ["workspace", "global"] : ["global"];
        const overrides = await Promise.all(lower.map(layer => readLayer(id, layer)
          .then(file => file !== "absent" && file.workflow.state === "active", () => true)));
        if (!current()) throw { code: "write_not_submitted" };
        if (overrides.some(Boolean)) {
          phase = "confirm";
          show();
          focusStart();
          return;
        }
      }
      if (draft && confirmed.workflow) {
        const picks = draft.graph.nodes.flatMap(node => {
          const pick = draft.model(node);
          return pick?.driver ? [{ kind: node.kind, pick }] : [];
        });
        if (picks.length && !await verifyWorkflowModels(ack, "saved", current, picks)) {
          if (!current()) throw { code: "write_not_submitted" };
          phase = "edit";
          proposal = undefined;
          comparison.replaceChildren();
          output.textContent = t("节点模型、后端或可用权限已变化，或无法核实目录。请重新选择模型后保存。",
            "The node model, driver or permissions changed, or the catalog could not be verified. Reselect the model before saving.");
          show();
          editor!.refreshModel();
          output.focus();
          return;
        }
      }
      // The bridge verifies the ticket, physical target, revision and state.
      receipt = action === "archive" ? await workflow_archive({ params, ack, current })
        : action === "delete" ? await workflow_delete({ params, ack, current })
        : await workflow_save({ params: { ...params, workflow: confirmed.workflow! }, ack, current });
      phase = "done";
      message = (locale === "zh-CN"
        ? `${layers[scope]}群星系统 ${id} 已${name}。`
        : `${layers[scope]} workflow ${id} · Action completed · ${name}.`);
      comparison.replaceChildren();
    } catch (error) {
      const failure = error as BridgeError;
      const request = failure?.request_id;
      const suffix = request && /^[0-9a-f]{32}$/.test(request) ? t(" 请求 ID ", " Request ID ") + request : "";
      if (failure?.code === "workflow_conflict") {
        phase = "review";
        message = t("版本冲突，未覆盖文件。请重读原目标并对照。",
          "Version conflict. The file was left intact. Reload the original target and compare.") + suffix;
      } else if (failure?.code === "write_not_submitted" || rejected.has(failure?.code)) {
        phase = !grant.current() ? "review" : editor ? "edit" : "confirm";
        message = failure.code === "write_not_submitted" ? t("本次操作未提交，请核对目标后重新确认。", "Nothing was submitted. Check the target and confirm again.") : t("Core 已拒绝本次操作。", "Core rejected this request. ");
        output.textContent = message;
        if (failure.code !== "write_not_submitted") {
          const render = phase !== "review" && generation() === confirmed.generation && available()
            ? editor ? diagnostic : reviewView?.diagnostic : undefined;
          output.append(workflowProblem(error, render));
        }
      } else {
        phase = "unknown";
        message = (locale === "zh-CN"
          ? `${name}结果未知。请先核实原目标，切勿重复提交。重读只能确认当前文件。${suffix}`
          : `${name} · Outcome unknown. Verify the original target first. Do not resubmit. Reloading only confirms the current file.${suffix}`);
      }
      if (phase !== "confirm") {
        proposal = undefined;
        comparison.replaceChildren();
      }
    }
    if (phase === "done" && readable()) void verify();
    else if (dialog.open) show();
    if (!dialog.open) return notify(false);
    if (phase === "edit") {
      editor!.refreshModel();
      output.focus();
    }
    else focusStart();
  }

  function readable() {
    return (!workspace || workspace === session.workspace) && session.allows("workflow_get");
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
        detail.output.textContent = t("正在预检已保存的版本…", "Checking the saved version…");
        try {
          const active = await effective();
          const report = await startPreflight(ack, workspace, ref, active.workflow);
          if (current()) detail.output.replaceChildren(workflowReport(report, active.workflow, locate));
        } catch (error) {
          if (current()) detail.output.replaceChildren(workflowProblem(error));
        } finally {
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

  async function verify() {
    if (verifying || !readable() || !validBusinessId(id)) return;
    const token = ++epoch;
    const owner = session.connection;
    const target = id;
    const authorization = options.authorize();
    verifying = true;
    latest = undefined;
    comparison.replaceChildren();
    if (dialog.open) {
      const focus = buttons.contains(document.activeElement);
      show();
      if (focus) body.focus();
    }
    const [physical, effective] = await Promise.allSettled([readLayer(target, scope), ...(workspace ? [readLayer(target)] : [])]);
    if (token !== epoch || target !== id || owner !== session.connection || !readable()) return;
    verifying = false;
    if (physical.status === "fulfilled") {
      const file = physical.value;
      latest = { file, grant: authorization };
      if (file === "absent") comparison.prepend(element("p", t("此层当前没有同 ID 的群星系统。", "This scope has no workflow with that ID.")));
      else {
        const detail = describe(file);
        comparison.prepend(element("h3", t("当前文件", "Current file")), detail.body);
        const active = effective?.status === "fulfilled" ? effective.value : undefined;
        if (phase === "done" && receipt?.state === "active" && receipt.revision === file.revision
          && active && active !== "absent" && active.scope === file.scope && active.revision === file.revision
          && file.workflow.state === "active" && !file.diagnostic && !active.diagnostic && grant.current()) {
          savedActions(file, detail, token);
        }
      }
      if (receipt && (file === "absent" ? receipt.revision !== "absent"
        : file.revision !== receipt.revision || file.workflow.state !== receipt.state)) {
        comparison.prepend(element("p", t("当前文件与写入回执不同，请核对其他修改。",
          "The current file differs from the confirmed version. Check for other changes."), "workflow-impact"));
      }
    } else comparison.prepend(element("p", t("未能核实原物理层。", "Could not verify the original storage scope.")), workflowProblem(physical.reason));
    if (effective?.status === "fulfilled") {
      const active = effective.value;
      comparison.prepend(element("p", active === "absent" ? t("当前没有同 ID 的有效群星系统。", "No workflow with this ID is currently in effect.")
        : (locale === "zh-CN"
          ? `当前生效 · ${layers[active.scope]} · ${active.revision}`
          : `Effective now · ${layers[active.scope]} · ${active.revision}`)));
    } else if (effective) comparison.prepend(t("未能核实有效版本。", "Could not verify the effective version."), workflowProblem(effective.reason));
    if (dialog.open) {
      const focus = buttons.contains(document.activeElement);
      show();
      if (focus) focusStart();
    }
  }

  function retain() {
    const fresh = retention();
    if (!dialog.open || !fresh) return;
    const file = latest?.file;
    grant = fresh;
    occupied = !saved && file && file !== "absent" ? { id, scope } : undefined;
    if (saved && file && file !== "absent") {
      revision = file.revision;
      // The source belongs to the physical version, not the editable fields.
      const source = file.workflow.workflow_preset;
      if (source === undefined) delete draft!.graph.workflow_preset;
      else draft!.graph.workflow_preset = source;
      draft!.changed();
    }
    ++epoch;
    discard = false;
    latest = proposal = undefined;
    phase = "edit";
    comparison.replaceChildren();
    output.textContent = saved ? t("已保留草稿中的编辑，预设来源沿用刚核对的版本。请手动合并，再次保存将整份替换该版本。",
      "Your edits were kept with the reviewed version’s preset source. Merge your changes manually before replacing that version.")
      : file && file !== "absent" ? t("此 ID 已有文件，请改用其他 ID 新建。",
        "A file with this ID already exists. Use a different ID to create the workflow.")
      : t("已保留新建草稿。请核对群星系统 ID 和图，重新确认新建。",
        "New workflow draft retained. Check the workflow ID and graph, then confirm creation again.");
    show();
    editor!.refreshModel();
    editor!.focus();
  }

  function update() {
    ++epoch;
    // Dismiss stale role picks and node removal confirmations. The pending
    // edge form belongs to the editor itself and stays mounted.
    dialog.querySelector<HTMLDialogElement>("dialog[open]")?.requestClose();
    latest = undefined;
    verifying = discard = viewing = false;
    check = undefined;
    comparison.replaceChildren();
    if (phase === "edit" || phase === "confirm") {
      phase = "review";
      proposal = undefined;
      id = draft?.graph.workflow_id ?? id;
      message = !draft ? t("原确认已失效，请返回目录重选。",
        "The original confirmation expired. Select the workflow again from the catalog.")
        : unnamed() ? t("新建草稿尚无有效 ID。请回到原工作区，保留草稿后继续填写。",
          "This new draft has no valid ID yet. Return to the original workspace and keep the draft to continue editing.")
        : t("原连接或目录已变化。请重读原目标，核对后再保留草稿继续编辑。",
          "The original connection or directory changed. Reload the original target and review it before keeping the draft and continuing.");
    }
    output.replaceChildren();
    if (dialog.open) {
      const focus = buttons.contains(document.activeElement) || editor?.fields.contains(document.activeElement);
      show();
      if (focus) focusStart();
    } else notify(false);
  }

  function openDialog() {
    if (action === "delete") dialog.showModal();
    else dialog.show();
  }

  function resume() {
    if (panel.hidden || dialog.open) return;
    openDialog();
    show();
    focusStart();
  }
  openDialog();
  if (editor) {
    show();
    if (saved?.diagnostic) output.append(diagnostic(saved.diagnostic));
    editor.focus();
  } else prepare();
  return { resume, update };
}

// Receipt-generation failures do not prove that a mutation was rejected.
const rejected = new Set([
  "invalid_workspace", "not_found", "storage_error", "core_closing", "workflow_invalid", "workflow_unsafe",
  "workflow_io_error", "protocol_error", "unsupported_command", "instance_changed", "request_id_conflict",
  "idempotency_full", "command_failed",
]);
