import { workflow_archive, workflow_delete, workflow_get, workflow_save, type WriteGuard } from "./bridge";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type {
  BridgeError, ProfileScope, WorkflowArchiveParams, WorkflowDiagnostic, WorkflowGetParams, WorkflowGetResult,
  WorkflowV1, WorkflowWriteReceipt,
} from "./types";
import { workflowDetail } from "./workflow-detail";
import { diagnosticText, resolveWorkflowLocation, workflowProblem, type WorkflowLocation } from "./workflow-diagnostics";
import { createWorkflowDraft, workflowId } from "./workflow-draft";
import { createWorkflowGraphEditor } from "./workflow-graph-editor";
import "./workflow-management.css";

const labels = { create: "新建", save: "保存", archive: "归档", restore: "恢复", delete: "永久删除" };
const layers = { global: "全局", workspace: "工作区", project: "项目" };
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
  check: WorkflowCheck | undefined;
  authorize(): WriteGuard | undefined;
  suspend(text: string, focus: boolean): void;
  finish(reload: boolean): void;
}

function impact(action: WorkflowAction, scope: ProfileScope, archived: boolean) {
  const lower = scope === "global" ? "" : "下层同 ID 的活动图可能重新生效，须重新选择。";
  const shadow = scope === "global" ? "上层同 ID 的活动图仍优先。" : "可能遮蔽下层同 ID 的活动图。";
  switch (action) {
    case "archive": return "只撤下此层群星系统，保留文件供恢复。" + lower;
    case "delete": return "永久删除此层的群星系统文件，无法撤销。" + lower;
    case "restore": return "重新启用此归档版本。" + shadow;
    case "create": return "仅在此层没有同 ID 文件时新建。" + shadow;
    case "save": return archived ? "整份替换此层群星系统，保存后仍为归档状态。"
      : "整份替换此层群星系统，包括模板引用、预算和布局。";
  }
}

function describe(saved: WorkflowGetResult) {
  const { workflow: { workflow_id, display_name, state }, scope, revision } = saved;
  return workflowDetail(saved, { workflow_id, display_name, state, scope, revision });
}

type Phase = "edit" | "confirm" | "writing" | "review" | "unknown" | "done";
type FileVersion = WorkflowGetResult | "absent";

// One dialog owns the original physical target, including while a request is
// suspended. Never reconstruct the editor from a receipt or a directory row.
export function openWorkflowManagement(options: Management) {
  const { panel, session, workspace, scope, action, saved } = options;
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
  let occupiedId: string | undefined;
  let proposal: { generation: number; workflow: WorkflowV1 | undefined } | undefined;
  let receipt: WorkflowWriteReceipt | undefined;
  let reviewView: ReturnType<typeof workflowDetail> | undefined;
  let latest: { file: FileVersion; grant: WriteGuard | undefined } | undefined;
  let verifying = false;
  let message = "";
  const available = () => dialog.open && grant.current();
  const editing = () => phase === "edit" && !discard && available();
  const draft = action === "save" || action === "create" ? createWorkflowDraft(scope, saved?.workflow) : undefined;
  const editor = draft && createWorkflowGraphEditor(draft, session, editing);
  if (editor) dialog.append(editor.fields);
  const generation = () => draft?.generation() ?? 0;
  const changed = () => !!draft && (draft.creating || draft.dirty() || revision !== saved?.revision);
  const unnamed = () => phase === "review" && action === "create" && !workflowId.test(id);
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
    heading.textContent = heading.title = graph.display_name || graph.workflow_id || "新群星系统";
    const dirty = changed();
    version.textContent = [layers[scope], revision === "absent" ? "新建" : revision.slice(0, 12),
      graph.state === "archived" ? "已归档" : "", dirty ? "未保存" : ""].filter(Boolean).join(" · ");
    version.title = revision;
    if (preview) {
      preview.disabled = dirty || !editing();
      preview.removeAttribute("aria-disabled");
      preview.title = dirty ? "请先保存，再从目录重选有效版本。" : "预检已保存的有效版本";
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
      button("返回核实", back);
      editTitle();
      version.textContent += " · 只读";
      return;
    }
    if (edit) {
      button("返回", back, "quiet");
      if (check) preview = button("预检", preflight);
      button(name + "…", prepare, "primary").disabled = !editing();
      editTitle();
      return;
    }
    const reviewing = phase === "review" || phase === "unknown" || phase === "done";
    heading.textContent = discard ? "放弃未保存的群星系统？" : phase === "writing" ? "正在" + name + "…"
      : reviewing ? "核对群星系统" : "确认" + name + "群星系统？";
    heading.title = heading.textContent;
    const shownId = discard ? draft!.graph.workflow_id : id;
    version.textContent = `${layers[scope]} · ${shownId || "未命名"}`;
    version.title = revision;
    identity.replaceChildren(element("dt", "工作区"), element("dd", workspace || "未打开项目"),
      element("dt", "物理层"), element("dd", layers[scope]), element("dt", "群星系统 ID"), element("dd", shownId || "未填写"),
      element("dt", "基准版本"), element("dd", revision));
    if (phase === "unknown" || receipt) identity.append(element("dt", "原 Core 实例"), element("dd", grant.ack.instance_id));
    if (receipt) identity.append(element("dt", "回执版本"), element("dd", receipt.revision));
    warning.textContent = discard ? "未保存的群星系统及未确认的连线将丢失。"
      : reviewing || phase === "writing" ? message : impact(action, scope, saved?.workflow.state === "archived");
    if (phase === "confirm" && !discard) {
      if (proposal?.workflow?.nodes.some(node => node.model !== undefined)
          && !grant.ack.capabilities.includes("workflow_model_selection")) {
        warning.textContent = "此图含节点模型。本次连接缺少 workflow_model_selection，不能保存或恢复，原选择已保留。";
        button(editor ? "继续编辑" : "取消", back);
        return;
      }
      if (scope === "project" && proposal?.workflow) warning.textContent += " 项目群星系统可随 Git 分享，请勿写入凭据或宿主配置。";
      if (proposal?.workflow) warning.textContent += " 下方为待提交的图，所列版本为写入前的基准。";
    }
    comparison.hidden = discard;
    if (discard) {
      if (retention()) button("保留草稿，继续编辑", retain);
      else button(phase === "edit" ? "保留草稿" : "取消放弃", back);
      button("放弃草稿并返回", finish, "workflow-danger");
    } else if (phase === "writing") {
      button("暂时收起", suspend);
    } else if (reviewing) {
      if (!receipt && !comparison.childElementCount) {
        const workflow = draft?.graph ?? saved!.workflow;
        comparison.append(element("h3", draft ? "保留的草稿 · 基准版本" : "原版本"),
          describe({ scope, revision, workflow }).body);
      }
      if (phase === "unknown" || draft && !receipt) button("暂时收起", suspend);
      if (phase !== "unknown" || latest) button(phase === "unknown" ? "已核实，返回目录" : "返回目录", back);
      if (draft && !receipt) {
        button("查看草稿", () => {
          viewing = true;
          show();
          focusStart();
        }).disabled = verifying;
      }
      if (!unnamed()) {
        button(verifying ? "正在重读…" : "重读原目标", verify).disabled = verifying || !readable();
        if (!readable()) warning.textContent += " 请回到原工作区，连接支持读取群星系统的 Core 后核实。";
      }
      if (draft && !receipt && !options.authorize()) warning.textContent += " 继续编辑需要原工作区的管理权限。";
      if (saved && !receipt && latest && (latest.file === "absent" || latest.file.workflow.state !== saved.workflow.state)) {
        warning.textContent += " 原文件已移除或启用状态已变化，不能直接覆盖。";
      }
      if (retention()) {
        button(saved ? "保留草稿，改用此版本编辑" : latest && latest.file !== "absent"
          ? "保留草稿，修改 ID" : "保留草稿，继续编辑", retain);
      }
    } else {
      button(editor ? "继续编辑" : "取消", back);
      button("确认" + name, submit, action === "delete" ? "workflow-danger" : "primary").disabled = !available();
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
      || !!saved && revision !== saved.revision);
  }

  function notify(focus: boolean) {
    options.suspend(`${workspace || "未打开项目"} · ${layers[scope]} · ${id} · ${name}　${message}`, focus);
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
      return element("p", text + "。标识缺失或重复，无法唯一定位。", "workflow-issue");
    }
    const go = element("button", text + " · 定位", "workflow-issue");
    const generation = draft!.generation();
    go.onclick = () => {
      if (draft!.current(generation) && !locate(issue)) go.title = "请先确认或取消连线，再核对图中字段。";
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
      ? { ...structuredClone(saved!.workflow), state: "active" as const } : undefined;
    if (editor && !workflow) return;
    if (workflow && workflow.workflow_id === occupiedId) {
      output.textContent = "此 ID 已有文件，请改用其他 ID 新建。";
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
    show();
    focusStart();
  }

  async function submit() {
    if (!available() || phase !== "confirm" || !proposal || discard || generation() !== proposal.generation) return;
    const confirmed = proposal;
    const { ack } = grant;
    const token = ++epoch;
    const params: WorkflowArchiveParams = !workspace && scope === "global"
      ? { scope, workflow_id: id, expected_revision: revision }
      : { workspace, scope, workflow_id: id, expected_revision: revision };
    const current = () => available() && grant.ack === ack && token === epoch && phase === "writing" && proposal === confirmed
      && generation() === confirmed.generation && id === params.workflow_id && revision === params.expected_revision;
    phase = "writing";
    message = "正在等待" + name + "回执…";
    output.replaceChildren();
    show();
    body.focus();
    try {
      // The bridge verifies the ticket, physical target, revision and state.
      receipt = action === "archive" ? await workflow_archive({ params, ack, current })
        : action === "delete" ? await workflow_delete({ params, ack, current })
        : await workflow_save({ params: { ...params, workflow: confirmed.workflow! }, ack, current });
      phase = "done";
      message = `${layers[scope]}群星系统 ${id} 已${name}。请从目录重新选择。`;
      comparison.replaceChildren();
    } catch (error) {
      const failure = error as BridgeError;
      const request = failure?.request_id;
      const suffix = request && /^[0-9a-f]{32}$/.test(request) ? " 请求 ID " + request : "";
      if (failure?.code === "workflow_conflict") {
        phase = "review";
        message = "版本冲突，未覆盖文件。请重读原目标并对照。" + suffix;
      } else if (failure?.code === "write_not_submitted" || rejected.has(failure?.code)) {
        phase = !grant.current() ? "review" : editor ? "edit" : "confirm";
        message = failure.code === "write_not_submitted" ? "本次操作未提交，请核对目标后重新确认。" : "Core 已拒绝本次操作。";
        output.textContent = message;
        if (failure.code !== "write_not_submitted") {
          const render = phase !== "review" && generation() === confirmed.generation && available()
            ? editor ? diagnostic : reviewView?.diagnostic : undefined;
          output.append(workflowProblem(error, render));
        }
      } else {
        phase = "unknown";
        message = `${name}结果未知。请先核实原目标，切勿重复提交。重读只能确认当前文件。${suffix}`;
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
    const state = session.connection;
    return (!workspace || workspace === session.workspace) && state.status === "connected"
      && state.negotiated.major === 1 && state.negotiated.minor === 7 && state.negotiated.capabilities.includes("workflows_read");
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

  async function verify() {
    if (verifying || !readable() || !workflowId.test(id)) return;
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
      if (file === "absent") comparison.prepend(element("p", "此层当前没有同 ID 的群星系统。"));
      else comparison.prepend(element("h3", "当前文件"), describe(file).body);
      if (receipt && (file === "absent" ? receipt.revision !== "absent"
        : file.revision !== receipt.revision || file.workflow.state !== receipt.state)) {
        comparison.prepend(element("p", "当前文件与写入回执不同，请核对其他修改。", "workflow-impact"));
      }
    } else comparison.prepend(element("p", "未能核实原物理层。"), workflowProblem(physical.reason));
    if (effective?.status === "fulfilled") {
      const active = effective.value;
      comparison.prepend(element("p", active === "absent" ? "当前没有同 ID 的有效群星系统。"
        : `当前生效 · ${layers[active.scope]} · ${active.revision}`));
    } else if (effective) comparison.prepend("未能核实有效版本。", workflowProblem(effective.reason));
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
    occupiedId = !saved && file && file !== "absent" ? id : undefined;
    if (saved && file && file !== "absent") revision = file.revision;
    ++epoch;
    discard = false;
    latest = proposal = undefined;
    phase = "edit";
    comparison.replaceChildren();
    output.textContent = saved ? "保留了全部草稿字段，请手动合并。再次保存将整份替换刚核对的版本。"
      : file && file !== "absent" ? "此 ID 已有文件，请改用其他 ID 新建。"
      : "已保留新建草稿。请核对群星系统 ID 和图，重新确认新建。";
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
      message = !draft ? "原确认已失效，请返回目录重选。"
        : unnamed() ? "新建草稿尚无有效 ID。请回到原工作区，保留草稿后继续填写。"
        : "原连接或目录已变化。请重读原目标，核对后再保留草稿继续编辑。";
    }
    output.replaceChildren();
    if (dialog.open) {
      const focus = buttons.contains(document.activeElement) || editor?.fields.contains(document.activeElement);
      show();
      if (focus) focusStart();
    } else notify(false);
  }

  function resume() {
    if (panel.hidden || dialog.open) return;
    dialog.show();
    show();
    focusStart();
  }
  dialog.show();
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
