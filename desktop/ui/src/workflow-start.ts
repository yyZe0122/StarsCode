import { validBusinessId } from "./business-id";
import { supportsVideoInput, videoMime } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { failureCapsule, failureSlot } from "./failure";
import { recoveryModels } from "./route-recovery";
import { openEdit, retainedTargets, type Edit } from "./edit-queue";
import { dispatchEdit, interrupted, pendingTemplate, refused, safeFields, unknownWrite } from "./stars-edits";
import { editRefusal, get_command_receipt, workflow_get, workflow_preflight, workflow_start, type WriteGuard } from "./bridge";
import { createMediaPicker, mediaFailure, mediaProblem, stageMedia, type MediaDraft } from "./media-input";
import type { ThreadSession } from "./session";
import { iconButton } from "./star-icons";
import { submitOnEnter } from "./submit-key";

import { automaticStarHint, element, modelHint, textProblem, uncertainWrites as uncertain } from "./turn";
import type { BridgeError, GetCommandReceiptParams, Mode, WorkflowGetResult, Negotiated, RequestId, StartTurnResult, WorkflowPreflightResult, WorkflowRef, WorkflowStartParams, WorkflowV1 } from "./types";
import { diagnosticText, workflowProblem, workflowReport, type WorkflowLocation } from "./workflow-diagnostics";
import { createWorkflowModelPicker } from "./workflow-model-picker";
import type { WorkflowPick } from "./workflow-model-choice";
import { presetLockKey } from "./workflow-presets";
import type { PendingWrite } from "./workflow-preset-batch";
import type { UpdateBlocker } from "./update-target";
import type { WorkflowSelection } from "./workflows";
import { createWorkflowWorkspace, sameWorkspace, workspaceKey } from "./workflow-workspace";
import "./workflow-start.css";

const scopes = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };


type LaunchInput = { input: string; mainModel?: WorkflowPick };

export function launchInput({ input, mainModel }: LaunchInput): LaunchInput {
  const raw: LaunchInput = { input };
  if (mainModel) {
    const { model, driver, configured } = mainModel;
    raw.mainModel = { model, ...(driver && { driver }), ...(configured !== undefined && { configured }) };
  }
  return raw;
}

interface StartDraft {
  local: Edit<LaunchInput>;
  resetPreset?(): void;
  mode: Mode;
  workspace: string;
  ref: WorkflowRef;
  input: string;
  mainModel?: WorkflowPick;
  edit: number;
  attachment?: MediaDraft;
  mediaError?: string;
  pending: boolean;
  failure?: BridgeError;
  receipts: (StartTurnResult & { workspace: string; request_id: RequestId; mainModel: string | undefined; conditions: string[] })[];
}

function target({ workspace, ref }: StartDraft) {
  const block = element("div", "", "workflow-start-target");
  block.append(element("p", workspace), element("strong", scopes[ref.scope] + " · " + ref.workflow_id),
    element("code", ref.revision));
  return block;
}

function sameRef(a: WorkflowRef, b: WorkflowRef) {
  return a.workflow_id === b.workflow_id && a.scope === b.scope && a.revision === b.revision;
}

class DefinitionConflict extends Error {
  readonly code = "workflow_conflict";
}

async function effective(workspace: string, ref: WorkflowRef) {
  const saved = await workflow_get({ params: { workspace, workflow_id: ref.workflow_id } });
  if (saved.workflow.workflow_id !== ref.workflow_id) throw { code: "workflow_conflict" };
  if (saved.scope !== ref.scope) throw new DefinitionConflict(t(
    "此目录中生效的是另一来源的工作流。请切换目录或重选工作流。",
    "Another scope supplies this workflow in the selected folder. Switch folders or choose the effective workflow."));
  if (saved.workflow.state !== "active") throw new DefinitionConflict(t(
    "此工作流已归档。请先恢复或选择其他工作流。", "This workflow is archived. Restore it or choose another workflow."));
  if (saved.revision !== ref.revision) throw new DefinitionConflict(t(
    "此工作流已更新。请重新选择并核对新版。", "This workflow changed. Select it again to review the new version."));
  return saved;
}

function targetProblem(error: unknown) {
  if (!(error instanceof DefinitionConflict)) return workflowProblem(error);
  const problem = element("p", error.message + " · " + error.code, "workflow-error");
  problem.setAttribute("role", "alert");
  return problem;
}

export function inputProblem(input: string) {
  return textProblem(input) || (!/\P{White_Space}/u.test(input)
    ? t("请填写非空白的任务正文。", "Enter a task that is not blank.") : "");
}

export function startPreflight(ack: Negotiated, workspace: string, workflow_ref: WorkflowRef, graph: WorkflowV1, main_model?: string) {
  return workflow_preflight({
    ack, params: { workspace, workflow_ref, ...(main_model === undefined ? {} : { main_model }) },
    expected_node_ids: graph.nodes.map(node => node.node_id),
  });
}

function startReport(result: WorkflowPreflightResult, graph: WorkflowV1, locate?: Parameters<typeof workflowReport>[2]) {
  const report = workflowReport(result, graph, locate);
  const counts = { allowed: 0, conditional: 0, blocked: 0 };
  for (const { state } of result.nodes) counts[state]++;
  const summary = element("strong", t(
    `已通过 ${counts.allowed} · 有条件 ${counts.conditional} · 阻塞 ${counts.blocked}`,
    `Passed ${counts.allowed} · Conditional ${counts.conditional} · Blocked ${counts.blocked}`));
  report.prepend(summary);
  const passed = element("details");
  passed.append(element("summary", t("查看通过项", "Show passed nodes")));
  const rows = report.querySelectorAll('button[data-state="allowed"]');
  if (rows.length) {
    rows.forEach(row => passed.append(row));
    report.append(passed);
  }
  return report;
}

function describeGraph(graph: WorkflowV1, canAnswer: boolean, canDraw: boolean) {
  const overview = element("section");
  const roles = element("ul");
  const locations = new Map<string, HTMLElement>();
  const gates: string[] = [];
  let seed: { port: string; modality: "image" | "video" } | undefined;
  let requiresImageOutput = false;
  for (const node of graph.nodes) {
    if (node.kind === "human_gate") {
      gates.push(node.node_id);
      const row = element("li", t("人工门 ", "Human gate ") + node.node_id);
      locations.set(node.node_id, row);
      roles.append(row);
      continue;
    }
    const ref = node.profile_ref;
    if (!ref) throw { code: "workflow_invalid" };
    const row = element("li", (node.kind === "star" ? t("恒星 ", "Star ") : t("行星 ", "Planet ")) + node.node_id);
    row.append(" · " + scopes[ref.scope] + t("模板 ", " template ") + ref.profile_id, element("code", ref.revision));
    locations.set(node.node_id, row);
    if (node.model) row.append(element("code", t("图中指定 ", "Set in workflow · ") + node.model));
    roles.append(row);
    if (node.kind === "planet" && node.inputs?.some(port => port.modality === "video")) {
      overview.append(element("p", node.node_id + t(" 接收视频，需要模板允许视频输入，且 Native Gemini 模型开启 videoInput。",
        " receives video. The template must allow video input and the Native Gemini model must have videoInput enabled.")));
    }
    for (const port of node.outputs ?? []) {
      if (port.modality === "text") continue;
      const name = node.node_id + "." + port.port_id;
      if (node.kind === "star") {
        if (seed) throw { code: "workflow_invalid" };
        seed = { port: port.port_id, modality: port.modality };
        const route = element("p", t("种子自动绑定到恒星 ", "Seed automatically bound to star "));
        route.append(element("bdi", node.node_id), t(" · 输出端口 ", " · Output port "), element("bdi", port.port_id),
          t(" · 类型 ", " · Type "), element("bdi", port.type_id));
        overview.append(route, element("p", port.modality === "video"
          ? t("请选择一个视频种子。恒星只转交原视频，无需视频理解能力。",
            "Choose a seed video. The star only passes the original video along and does not need video understanding.")
          : t("请选择一张图片种子。恒星只转交原图，实际接收图片的行星须支持识图。",
            "Choose a seed image. The star forwards the original image. Planets that receive it must support image input.")));
      } else if (port.modality === "image") {
        requiresImageOutput = true;
        overview.append(element("p", name + t(" 将请求绘图。该行星需要支持 imageOutput 的 Native Responses 模型和图片输出权限。",
          " will request image generation. This planet needs a Native Responses model with imageOutput enabled and permission to output images.")));
      } else overview.append(element("p", name + t(" 只转交本次获准的输入视频。", " only forwards the approved input video from this attempt.")));
    }
  }
  overview.append(element("p", t("将在此项目新建会话。恒星与行星的权限和工作目录不变，启动时冻结群星系统与各节点模板。",
    "A new conversation will start in this project. Star and planet permissions and working directories stay the same. The workflow and each node’s template are fixed at launch.")));
  if (gates.length) {
    overview.append(element("p", t("人工门 · ", "Human gates · ") + gates.join(t("、", ", ")) + t("。审批时允许表示放行，拒绝表示要求修改。", ". Choose “Allow once” to proceed or “Deny” to request changes.")));
    if (!canAnswer) overview.append(element("p", t("本窗口的待处理项只读，须由有审批权限的其他端处理。",
      "Pending items are read-only in this window. Use another client with approval permission."), "workflow-start-warning"));
  } else overview.append(element("p", t("未设置人工门。", "No human gates.")));
  const versions = element("details");
  versions.append(element("summary", t("角色与模板版本", "Roles and template versions")), roles);
  overview.append(versions);
  if (requiresImageOutput && !canDraw) overview.append(element("p", t("此图的绘图行星需要 media 权限。",
    "Image-generating planets in this workflow require media permission."), "workflow-error"));
  function locate({ node_id }: WorkflowLocation) {
    const row = node_id && locations.get(node_id);
    if (!row) return false;
    versions.open = true;
    row.tabIndex = -1;
    row.focus();
    return true;
  }
  return { overview, seed, requiresImageOutput, supported: !requiresImageOutput || canDraw, locate };
}

function message(draft: StartDraft) {
  if (draft.pending) return t("正在等待启动回执，请勿重复提交。", "Waiting for launch confirmation. Do not resubmit.");
  if (draft.mediaError) return draft.mediaError;
  const failure = draft.failure;
  if (!failure) return draft.local.read()?.reason ?? draft.local.problem() ?? "";
  const info = [failure.code, failure.request_id].filter(Boolean).join(" · ");
  if (uncertain.has(failure.code)) {
    return unknownWrite + "\n" + info;
  }
  if (failure.code === "write_not_submitted") {
    return t("未投递。请核对连接、图版本和正文。任务正文按 UTF-8 计算，最多 1 MiB。\n",
      "Not sent. Check the connection, graph version and task. The task body can be up to 1 MiB in UTF-8.\n") + info;
  }
  if (failure.code === "invalid_workspace") return t("工作目录不可用，请刷新后核对目录或改选项目。", "Folder unavailable. Refresh to check the folder or choose another project.") + "\n" + info;
  const hint = modelHint(failure.code);
  if (hint) return t("群星系统启动被拒绝。", "Workflow launch rejected. ") + hint + "\n" + info;
  const conflict = failure.code === "workflow_conflict" || failure.code === "profile_conflict" || failure.code === "not_found";
  return (conflict ? t("上次启动时图或模板已失效，请刷新目录后重选。",
    "The graph or template was invalid at the last launch. Refresh the catalog and select it again.") : t("上次启动被拒绝，请核对后重新打开启动面板。",
    "The last launch was rejected. Check the details and reopen the launch panel.")) + "\n" + info;
}

function dialogFor(title: string, host: HTMLElement = document.body) {
  const dialog = element("dialog", "", "workflow-start");
  dialog.setAttribute("aria-label", title);
  const header = element("header", "", "line");
  const close = iconButton(element("button", "", "quiet icon"), "close", t("关闭", "Close"));
  close.onclick = () => dialog.close();
  header.append(element("h2", title), close);
  const body = element("div", "", "workflow-start-body");
  body.tabIndex = 0;
  dialog.append(header, body);
  host.append(dialog);
  dialog.onclose = () => dialog.remove();
  return { dialog, body };
}

// A saved detail must share the session's launch drafts, receipts and locks.
const launchers = new WeakMap<ThreadSession, ReturnType<typeof createWorkflowStart>["mount"]>();
export function mountSavedRun(session: ThreadSession, item: WorkflowSelection, actions: HTMLElement, dismiss: () => void) {
  launchers.get(session)?.(item, actions, () => item.current() ? 0 : undefined, dismiss);
}

export function createWorkflowStart(session: ThreadSession, openTree: (id: string, workspace: string) => void) {
  const targets = createWorkflowWorkspace(session);
  let useChain: (ref: WorkflowRef, workspace?: string, name?: string) => void;
  let recordStarted: (workspace: string, treeId: string, ref: WorkflowRef, ack: Negotiated) => void;
  function use(ref: WorkflowRef, workspace = session.workspace, name?: string) { useChain(ref, workspace, name); }
  const drafts = new Map<string, StartDraft>();
  const records = element("button", t("群星草稿与回执", "Workflow drafts and receipts"), "quiet");
  records.setAttribute("aria-haspopup", "dialog");
  records.hidden = true;
  let history: { dialog: HTMLDialogElement; current(): boolean; render(): void } | undefined;
  let active: { host: HTMLElement; draft: StartDraft; current(): boolean; render(): void; checking(): boolean; discarded(resetModel: boolean): void; dispose(): void } | undefined;

  function updateBlockers() {
    const blockers: UpdateBlocker[] = [];
    // entries() intentionally filters the receipt UI by current permissions.
    // An update also has to protect drafts hidden by a connection change.
    for (const draft of drafts.values()) {
      const { workspace, ref } = draft;
      const location = [t("群星", "Stars"), workspace, scopes[ref.scope], ref.workflow_id, ref.revision].join(" · ");
      const target = { kind: "receipts" as const, row: () => records };
      if (locked(draft)) blockers.push({ location, target, reason: t("请等待启动回执，结果未知时在「通知与回执」中核实群星启动。",
        "Wait for the launch receipt or verify the launch in Notifications and receipts.") });
      if (draft.attachment || active?.draft === draft && active.checking()) blockers.push({ location, target,
        reason: t("请在准备页处理或移除种子附件。", "Finish handling or remove the seed attachment on the launch form.") });
      if ((draft.input || draft.mainModel)
          && JSON.stringify(draft.local.read()?.raw) !== JSON.stringify(launchInput(draft))) blockers.push({ location, target, reason: t("请回到同一版本的准备页处理任务正文和本次选模。",
        "Return to this workflow version to review the task and model on the launch form.") });
    }
    for (const { workspace, id, scope } of locks.values()) blockers.push({
      target: { kind: "drafts" },
      location: [t("群星", "Stars"), workspace, scope, id].filter(Boolean).join(" · "),
      reason: t("请先核实原角色或工作流的写入回执。", "Verify the original role or workflow write receipt first."),
    });
    return blockers;
  }

  function entries() {
    const mode = session.connection.status === "connected" && session.allows("workflow_get") && session.connection.negotiated.mode;
    if (mode) {
      for (const { workspace, scope, id, draftId } of retainedTargets("workflow-start", mode === "persistent")) {
        if (!Object.hasOwn(scopes, scope) || !validBusinessId(id) || !/^[0-9a-f]{64}$/.test(draftId)) continue;
        draftFor(workspace, { scope: scope as WorkflowRef["scope"], workflow_id: id, revision: draftId }, mode);
      }
    }
    return [...drafts.values()].filter(d => d.mode === mode
      && (d.pending || d.failure || d.input || d.mainModel || d.attachment || d.mediaError || d.receipts.length || d.local.read()));
  }

  function reset() {
    active?.dispose();
    active = undefined;
  }

  function update() {
    if (active && !active.current()) reset();
    if (history && !history.current()) history.dialog.close();
    const items = entries();
    records.hidden = !items.length;
    const verify = items.some(d => d.failure && uncertain.has(d.failure.code));
    records.textContent = verify ? t("群星启动待核实", "Verify workflow launch") : t("群星草稿与回执", "Workflow drafts and receipts");
  }

  function changed(draft?: StartDraft, seedChanged = false) {
    if (draft) {
      const raw = launchInput(draft);
      const prior = draft.local.read();
      if (!draft.input && !draft.mainModel && !locked(draft)) {
        if (prior) draft.local.discard();
      } else if (seedChanged || JSON.stringify(prior?.raw) !== JSON.stringify(raw)) {
        const { safe, missing } = safeFields(raw);
        draft.local.change(raw, safe, { missing });
      }
    }
    update();
    if (active && draft === active.draft) active.render();
    if (history?.dialog.open) history.render();
  }

  function forgetTree(tree: string) {
    for (const draft of drafts.values()) {
      draft.receipts = draft.receipts.filter(r => r.tree_id !== tree);
    }
    changed();
  }

  function discarded(draft: StartDraft) {
    const resetModel = !!draft.mainModel;
    draft.input = "";
    draft.edit++;
    delete draft.mainModel;
    delete draft.failure;
    delete draft.mediaError;
    delete draft.attachment;
    if (active?.draft === draft && active.current()) active.discarded(resetModel);
    draft.resetPreset?.();
    changed(draft);
  }

  // Still reachable if a template is edited, withdrawn or no longer readable.
  // This is a local draft list, separate from Core's archived conversation.
  records.onclick = () => {
    if (history?.dialog.open || records.hidden) return;
    const { connection } = session;
    if (connection.status !== "connected" || !session.allows("workflow_get")) return;
    const mode = connection.negotiated.mode;
    const current = () => session.connection === connection && connection.negotiated.mode === mode && session.allows("workflow_get");
    const { dialog, body } = dialogFor(t("群星草稿与回执", "Workflow drafts and receipts"));
    function render() {
      body.replaceChildren(element("p", t("重新选择同一目录和版本即可继续编辑。附件仅留在本窗口。",
        "Select the same folder and workflow version to resume. Attachments stay in this window.")));
      for (const draft of entries()) {
        const section = element("section");
        section.append(target(draft));
        if (draft.mainModel) section.append(element("p", t("草稿主模型 · ", "Draft primary model · ") + draft.mainModel.model));
        if (draft.attachment) {
          const { file } = draft.attachment;
          section.append(element("p", (videoMime(file.type) ? t("视频", "Video") : t("图片", "Image")) + t("种子 · ", " seed · ") + file.name + " · " + file.size.toLocaleString(locale) + t(" 字节", " bytes")));
        }
        if (draft.input) {
          const copy = element("textarea");
          copy.readOnly = true;
          copy.setAttribute("aria-label", t("群星系统启动草稿", "Workflow launch draft"));
          copy.value = draft.input;
          section.append(copy);
        }
        const failure = draft.failure;
        const warning = message(draft);
        if (warning) section.append(element("p", warning, "workflow-start-warning"));
        if (failure?.failure) section.append(failureCapsule(failure.failure));
        if (failure && uncertain.has(failure.code)) {
          const ticket = draft.local.read()?.receipt;
          const confirm = element("button", t("查询原请求回执", "Check original receipt"));
          confirm.disabled = !ticket;
          confirm.onclick = () => {
            if (!dialog.open || !current() || draft.failure !== failure || !ticket || draft.local.pending()) return;
            confirm.disabled = true;
            checkLaunch(draft, ticket, current);
          };
          section.append(confirm);
        } else if (!draft.pending && (draft.input || draft.mainModel || draft.attachment || draft.local.read())) {
          const discard = element("button", t("放弃此稿", "Discard this draft"));
          const version = draft.edit;
          discard.onclick = () => {
            if (!dialog.open || !current() || version !== draft.edit || locked(draft) || !draft.local.discard()) return;
            discarded(draft);
          };
          section.append(discard);
        }
        for (const { workspace, request_id, tree_id, run_id, mainModel, conditions } of draft.receipts) {
          const result = element("div", "", "workflow-start-receipt");
          result.append(element("p", t("提交时主模型 · ", "Primary model at submission · ") + (mainModel ?? t("按图或模板，未指定时自动选择", "Workflow or profile setting, otherwise automatic"))),
            element("code", t("请求 ID ", "Request ID ") + request_id), element("code", t("树 ID ", "Tree ID ") + tree_id),
            element("code", t("首轮 ID ", "First turn ID ") + run_id));
          if (conditions.length) result.append(element("p", t("有条件通过预检 · ", "Conditional preflight · ") + conditions.join(" · "), "workflow-start-warning"));
          const follow = element("button", t("打开此树", "Open this tree"));
          follow.onclick = () => {
            if (!dialog.open || !current() || session.isRemoved(tree_id)) return;
            if (!session.supports("core")) {
              follow.textContent = t("请先重新连接", "Reconnect first");
              return;
            }
            dialog.close();
            openTree(tree_id, workspace);
          };
          result.append(follow);
          section.append(result);
        }
        body.append(section);
      }
    }
    history = { dialog, current, render };
    dialog.addEventListener("close", () => {
      if (history?.dialog === dialog) history = undefined;
    });
    render();
    dialog.showModal();
    body.focus();
  };

  function checkLaunch(draft: StartDraft, ticket: GetCommandReceiptParams, current: () => boolean) {
    const { local, workspace, ref } = draft;
    local.verify(async ctx => {
      try {
        if (!current() || ticket.method !== "workflow_start") return;
        const { command_receipt } = await get_command_receipt({ params: ticket });
        if (!current() || command_receipt.state !== "done" || !command_receipt.reply) return;
        const frame = JSON.parse(command_receipt.reply);
        if (frame.request_id !== ticket.request_id || Object.keys(frame).length !== 3) return;
        if (frame.kind === "error" && !uncertain.has(frame.code) && editRefusal(ticket.method, frame.code)) {
          draft.failure = { code: frame.code, request_id: ticket.request_id };
          ctx.fail(interrupted);
          return;
        }
        if (frame.kind !== "result" || !frame.value || Object.keys(frame.value).length !== 2) return;
        const { tree_id, run_id } = frame.value;
        if (![tree_id, run_id].every(id => typeof id === "string" && /^[0-9a-f]{32}$/.test(id))) return;
        const currentDraft = local.read()!;
        const original = currentDraft.receiptGeneration === currentDraft.generation;
        ctx.applied(ref.revision);
        delete draft.failure;
        if (!session.isRemoved(tree_id)) {
          draft.receipts.unshift({ workspace, tree_id, run_id, request_id: ticket.request_id,
            mainModel: original ? draft.mainModel?.model : undefined, conditions: [] });
          if (current() && session.connection.status === "connected") {
            recordStarted?.(workspace, tree_id, ref, session.connection.negotiated);
            session.markWorkflowTree(tree_id);
            session.refreshRoots(workspace);
          }
        }
        if (original) {
          draft.input = "";
          delete draft.mainModel;
          delete draft.attachment;
        } else if (draft.attachment) delete draft.attachment.staged;
      } finally {
        if (local.read()?.receipt) ctx.unknown(unknownWrite);
        changed(draft);
      }
    });
  }

  function draftFor(workspace: string, ref: WorkflowRef, mode = session.connection.status === "connected" ? session.connection.negotiated.mode : undefined) {
    if (!mode) throw { code: "instance_changed" };
    const key = JSON.stringify([mode, workspaceKey(workspace), ref.scope, ref.workflow_id, ref.revision]);
    const previous = drafts.get(key);
    if (previous) return previous;
    const local = openEdit<LaunchInput>({ workspace, scope: ref.scope, kind: "workflow-start", id: ref.workflow_id,
      draftId: ref.revision, resource: key, persistent: mode === "persistent",
      location: [t("群星启动", "Workflow launch"), workspace, scopes[ref.scope], ref.workflow_id, ref.revision].join(" · ") }, ref.revision);
    const restored = local.read();
    const draft: StartDraft = { mode, workspace, ref: { ...ref }, input: restored?.raw.input ?? "", local,
      edit: 0, pending: false, receipts: [] };
    if (restored?.raw.mainModel) draft.mainModel = restored.raw.mainModel;
    if (restored?.receipt) draft.failure = { code: "run_unresolved", request_id: restored.receipt.request_id };
    local.setDiscardHandler({ locked: () => locked(draft), discarded: () => discarded(draft) });
    drafts.set(key, draft);
    return draft;
  }

  function locked(draft: StartDraft) {
    return draft.pending || !!draft.failure && uncertain.has(draft.failure.code);
  }

  // All entry points reserve the same target and version before yielding. Only the
  // submitted revision may be cleared, even if the user edits back to it.
  async function submit(draft: StartDraft, workspace: string, guard: WriteGuard, confirmMain: (current: () => boolean) => Promise<boolean>,
    dismiss: () => void, report?: WorkflowPreflightResult, requiresImageOutput = false,
    seed?: NonNullable<ReturnType<typeof describeGraph>["seed"]>, render = update) {
    // A reopened draft may use a different spelling. Freeze this confirmation's
    // actual path, while the guard still owns the exact view and generation.
    const { ref, input, edit, attachment, mainModel } = draft;
    const { ack } = guard;
    const unchanged = () => draft.edit === edit && draft.input === input && draft.mainModel === mainModel
      && draft.attachment === attachment;
    const confirmed = () => guard.current() && targets.usable(workspace) && !session.deleteBlocked
      && ack.mode === draft.mode && session.allows("workflow_start") && unchanged();
    if (!sameWorkspace(workspace, draft.workspace) || locked(draft) || !confirmed() || inputProblem(input) || !!seed !== !!attachment) return false;
    if (attachment && mediaProblem(attachment, ack, seed?.modality)) return false;
    const params: WorkflowStartParams = { workspace, workflow_ref: ref, input };
    if (mainModel) params.main_model = mainModel.model;
    draft.pending = true;
    delete draft.failure;
    delete draft.mediaError;
    changed(draft);
    let request_id = "";
    let launching = false;
    let result: StartTurnResult;
    try {
      if (targets.globalTarget(workspace)) {
        const folder = await targets.preview();
        if (!folder?.exists || !sameWorkspace(folder.path, workspace)) {
          draft.failure = { code: "invalid_workspace" };
          return false;
        }
      }
      if (!confirmed()) throw { code: "write_not_submitted" };
      const saved = await effective(workspace, ref);
      if (saved.diagnostic || launchBlocked(workspace, saved)) throw { code: "workflow_conflict" };
      if (!confirmed()) throw { code: "write_not_submitted" };
      if (attachment && seed) {
        try {
          const staged = attachment.staged?.scope.workspace;
          const mediaWorkspace = staged && sameWorkspace(staged, workspace) ? staged : workspace;
          const media_id = await stageMedia(attachment, { workspace: mediaWorkspace }, { ack, current: confirmed }, () => {
            if (confirmed()) render();
          });
          params.seed_attachment = { port_id: seed.port, media_id };
        } catch (error) {
          const failure = error as BridgeError;
          const hint = mediaFailure(attachment, failure);
          if (draft.attachment === attachment || attachment.invalid && uncertain.has(failure.code)) {
            draft.mediaError = attachment.invalid || [t("附件未就绪，群星系统未投递。", "The attachment is not ready. The workflow request was not sent."), hint, failure.code, failure.request_id].filter(Boolean).join(" · ");
          }
          return false;
        }
      }
      if (!confirmed() || !await confirmMain(confirmed) || !confirmed()) {
        draft.failure = { code: "write_not_submitted" };
        return false;
      }
      result = await dispatchEdit(draft.local, launchInput(draft), async ctx => {
        let ticket: GetCommandReceiptParams | undefined;
        try {
          const outcome = await workflow_start({ params, ack, current: () => ctx.current() && confirmed()
            && !launchBlocked(workspace, saved), requiresImageOutput, remember(value) {
              ctx.remember(value);
              ticket = value;
              launching = true;
            } }, id => { request_id = id; });
          ctx.applied(ref.revision);
          return outcome;
        } catch (error) {
          const failure = error as BridgeError;
          if (refused(ticket, failure) && !uncertain.has(failure.code)) {
            ctx.fail(interrupted);
            throw failure;
          }
          if (!ticket) {
            ctx.fail(interrupted);
            throw { code: "write_not_submitted" };
          }
          ctx.unknown(unknownWrite);
          throw { code: "run_unresolved", request_id: ticket.request_id };
        }
      });
    } catch (error) {
      const failure = error as BridgeError;
      // A failed read before dispatch can never be an unknown launch.
      draft.failure = !launching && uncertain.has(failure.code) ? { code: "write_not_submitted" } : failure;
      if (launching && attachment && draft.attachment === attachment && !uncertain.has(draft.failure.code)) {
        const hint = mediaFailure(attachment, draft.failure);
        if (attachment.invalid || hint) {
          draft.mediaError = [t("群星系统启动被拒绝。", "Workflow launch rejected."), modelHint(draft.failure.code), hint || attachment.invalid, draft.failure.code, draft.failure.request_id].filter(Boolean).join(" · ");
        }
      }
      return false;
    } finally {
      draft.pending = false;
      if (draft.failure || draft.mediaError) changed(draft);
    }
    const follow = confirmed() && !document.querySelector("dialog:modal");
    if (unchanged()) {
      draft.input = "";
      delete draft.mainModel;
      delete draft.attachment;
    } else if (attachment && draft.attachment === attachment) {
      // A later edit keeps the file, but this launch consumed its upload ID.
      delete attachment.staged;
    }
    if (!session.isRemoved(result.tree_id)) {
      const conditions = report?.nodes.filter(node => node.state === "conditional").map(node => node.node_id + " · " + node.reason) ?? [];
      draft.receipts.unshift({ ...result, workspace, request_id, mainModel: params.main_model, conditions });
      if (session.connection.status === "connected" && session.connection.negotiated.mode === draft.mode
          && session.allows("workflow_get")) {
        recordStarted(workspace, result.tree_id, ref, ack);
        session.markWorkflowTree(result.tree_id);
        session.refreshRoots(workspace);
      }
      // Record the receipt before following. A failed follow cannot trigger
      // a second start or hide the IDs from the receipt history.
      const open = follow && guard.current() && session.supports("core") && !session.isRemoved(result.tree_id);
      changed(draft);
      if (open) {
        reset();
        dismiss();
        openTree(result.tree_id, workspace);
      }
    } else changed(draft);
    return true;
  }

  const locks = new Map<string, PendingWrite>();
  function writePending(workspace: string, saved: Pick<WorkflowGetResult, "scope" | "workflow">) {
    return locks.has(presetLockKey(workspace, saved.scope, "workflow", saved.workflow.workflow_id))
      || saved.workflow.nodes.some(({ profile_ref: ref }) => ref && locks.has(presetLockKey(workspace, ref.scope, "profile", ref.profile_id)));
  }
  function launchBlocked(workspace: string, saved: Pick<WorkflowGetResult, "scope" | "workflow">) {
    return writePending(workspace, saved)
      || pendingTemplate({ workspace, kind: "workflow", scope: saved.scope, id: saved.workflow.workflow_id })
      || saved.workflow.nodes.some(({ profile_ref: ref }) => ref
        && pendingTemplate({ workspace, kind: "profile", scope: ref.scope, id: ref.profile_id }));
  }
  function run(draft: StartDraft, workspace: string, guard: WriteGuard, report: WorkflowPreflightResult,
    confirmMain: (current: () => boolean) => Promise<boolean>, dismiss: () => void) {
    if (!sameRef(report.workflow_ref, draft.ref) || report.nodes.some(node => node.state === "blocked")) return;
    const current = () => guard.current() && guard.ack.capabilities.includes("workflows");
    return submit(draft, workspace, { ack: guard.ack, current }, confirmMain, dismiss, report);
  }
  const direct = { draftFor, locked, message, changed, run, locks, writePending, use, targets };

  // The controller returns no generation while a management operation is open.
  function mount(item: WorkflowSelection, actions: HTMLElement, editGeneration: () => number | undefined, dismiss: () => void) {
    const launch = element("button", t("▶ 运行…", "▶ Run…"), "primary");
    actions.append(launch);
    const { connection, workspace } = session;
    if (connection.status !== "connected" || !connection.negotiated.capabilities.includes("workflows")
        || item.saved.workflow.state !== "active" || item.saved.diagnostic) {
      launch.disabled = true;
      launch.title = item.saved.workflow.state !== "active" || item.saved.diagnostic
        ? t("请选择已启用且无诊断的有效群星系统。", "Select an active, effective workflow with no diagnostics.") : t("本次连接不支持群星系统启动。", "This connection cannot start workflows.");
      return;
    }
    const ref = { ...item.ref };
    if (launchBlocked(workspace, item.saved)) {
      launch.disabled = true;
      launch.title = t("请先核实未收到回执的预设写入。", "Verify the pending preset write first.");
      return;
    }
    launch.onclick = () => {
      const version = editGeneration();
      if (version === undefined) {
        launch.textContent = t("请先核实管理操作", "Verify the management action first");
        return;
      }
      if (!item.current() || session.connection !== connection || workspace !== session.workspace
        || !sameWorkspace(workspace, item.workspace) || !sameRef(item.ref, ref) || editGeneration() !== version
        || launchBlocked(workspace, item.saved)) return;
      dismiss();
      use(ref, workspace, item.saved.workflow.display_name);
    };
  }

  function inline(ref: WorkflowRef, host: HTMLElement, workspace: string, title?: (name: string) => void) {
    reset();
    const { generation, connection } = session;
    if (!targets.usable(workspace) || session.deleteBlocked || connection.status !== "connected" || !session.allows("workflow_start")) return;
    const ack = connection.negotiated;
    const draft = draftFor(workspace, ref);
    const current = (): boolean => active?.current === current && host.isConnected && !host.closest("[hidden]") && generation === session.generation
      && session.connection === connection && connection.status === "connected" && connection.negotiated === ack
      && draft.mode === ack.mode && session.allows("workflow_start") && targets.usable(workspace) && !session.deleteBlocked;
    const footer = element("footer");
    const fields = element("section", "", "workflow-start-fields");
    const checks = element("section", t("正在核对当前项目的有效版本…", "Checking the effective version for this project…"));
    checks.setAttribute("role", "status");
    const plan = element("details");
    const summary = element("summary", t("运行详情", "Run details"));
    plan.append(summary, checks);
    host.replaceChildren(fields, footer, plan);
    const label = element("label", t("本次任务", "Task for this run"));
    const input = element("textarea");
    input.autocomplete = "off";
    input.spellcheck = false;
    input.rows = 4;
    input.placeholder = t("描述任务目标、范围和交付物…", "Describe your goals, scope and deliverables…");
    input.value = draft.input;
    label.append(input);
    const bar = element("div", "", "line");
    const feedback = element("p");
    const launchFailure = failureSlot();
    feedback.setAttribute("role", "status");
    feedback.tabIndex = 0;
    const send = element("button", t("启动任务 →", "Start task →"), "primary");
    send.title = send.textContent + " (Enter)";
    const recheck = iconButton(element("button", "", "quiet icon"), "refresh", t("重新预检", "Run preflight again"));
    const modelRow = element("div");
    let model: ReturnType<typeof createWorkflowModelPicker> | undefined;
    let verification = 0;
    let checking = false;
    let checkedModel: WorkflowPick | undefined;
    let checkedReport: WorkflowPreflightResult | undefined;
    let verified: WorkflowGetResult | undefined;
    let completed = false;
    let seed: ReturnType<typeof describeGraph>["seed"];
    let requiresImageOutput = false;
    function editSeed() {
      draft.edit++;
      if (draft.mediaError && draft.failure && !uncertain.has(draft.failure.code)) delete draft.failure;
      delete draft.mediaError;
      // Invalidate stale discard buttons without adding the file to storage.
      changed(draft, true);
    }
    const attachments = createMediaPicker(() => {
      if (!current() || !seed || locked(draft) || completed || !ack.capabilities.includes("media")
          || seed.modality === "video" && !supportsVideoInput(ack)) return;
      const edit = draft.edit;
      const port = seed;
      return {
        ack,
        current: () => current() && !locked(draft) && !completed
          && sameRef(ref, draft.ref) && port.port === seed?.port && port.modality === seed.modality,
        unchanged: () => edit === draft.edit,
      };
    }, items => {
      if (!current() || locked(draft) || completed) return;
      if (items.length === 1) draft.attachment = items[0];
      else if (!items.length) delete draft.attachment;
      else return;
      editSeed();
    }, input, render);
    const candidates = element("div", "", "line recovery-actions");
    fields.append(label, attachments.row, feedback, launchFailure.host, candidates);
    bar.append(attachments.pick, send);
    footer.append(bar);
    const controls = element("div", "", "line workflow-start-options");
    controls.append(modelRow, recheck);
    checks.before(controls);
    let ready = false;
    let note = "";
    function render() {
      if (input.value !== draft.input) input.value = draft.input;
      const locked = draft.failure && uncertain.has(draft.failure.code);
      const frozen = draft.pending || !!locked || completed;
      const video = seed?.modality === "video";
      const canUpload = video ? supportsVideoInput(ack) : ack.capabilities.includes("media");
      attachments.pick.hidden = !seed;
      attachments.render(draft.attachment ? [draft.attachment] : [], canUpload && seed ? ack : undefined, frozen, seed?.modality ?? "image");
      const seedProblem = !seed ? "" : !canUpload
          ? t("种子附件需要 media 权限。", "Seed attachments require media permission.")
        : draft.attachment ? mediaProblem(draft.attachment, ack, seed.modality)
        : t("请为恒星端口 ", "For star port ") + seed.port + (video ? t(" 选择 MP4 或 WebM，最多 8 MiB、60 秒。", ", choose an MP4 or WebM video up to 8 MiB and 60 seconds.") : t(" 选择 PNG、JPEG 或 WebP 图片，最多 512 KiB。", ", choose a PNG, JPEG or WebP image up to 512 KiB."));
      model?.setBusy(frozen);
      input.readOnly = frozen;
      recheck.disabled = checking || frozen;
      const modelProblem = draft.mainModel !== undefined && model && !model.valid() ? t("本次主模型不可用，请重新核对或清除本次指定。",
        "The primary model for this run is unavailable. Check again or clear your selection.") : "";
      const problem = modelProblem || seedProblem || inputProblem(draft.input);
      send.disabled = !ready || checkedModel !== draft.mainModel || frozen || attachments.checking || !!problem;
      const status = message(draft);
      launchFailure.show(draft.failure?.failure);
      candidates.hidden = draft.failure?.code !== "model_route_failed";
      feedback.textContent = locked ? status + t("\n请在顶部「通知与回执」中打开「群星启动待核实」核实解锁。",
        "\nOpen “Verify workflow launch” under “Notifications and receipts” to check the result and unlock.")
        : !draft.pending && seedProblem && status && !status.includes(seedProblem) ? seedProblem + "\n" + status
        : textProblem(draft.input) || modelProblem || status || note || (input.value ? problem : seedProblem);
      summary.textContent = !ready && !checking && !frozen ? t("查看阻塞原因", "Review blockers")
        : t("模型与运行详情", "Model and run details") + (draft.mainModel ? " · " + draft.mainModel.model : "");
    }
    input.oninput = () => {
      if (!current()) return;
      draft.input = input.value;
      draft.edit++;
      changed(draft);
    };
    recheck.onclick = () => {
      if (!current() || recheck.disabled) return;
      delete draft.failure;
      void verify();
    };
    async function confirm() {
      if (!current() || host.inert || !ready || draft.pending || attachments.checking || send.disabled || inputProblem(draft.input)
          || checkedModel !== draft.mainModel || !model?.valid()) return;
      const attachment = draft.attachment;
      if (!!seed !== !!attachment || (attachment && mediaProblem(attachment, ack, seed?.modality))) return;
      const text = draft.input;
      const valid = () => current() && !host.inert && input.value === text && !!model?.valid() && !!verified && !launchBlocked(workspace, verified);
      input.focus();
      ready = false;
      completed = await submit(draft, workspace, { ack, current: valid }, model.confirmMain, () => {}, checkedReport, requiresImageOutput, seed, render);
      if (completed) {
        note = t("已启动。请在「通知与回执」中查看「群星草稿与回执」。如需再次启动，请重新打开准备页。",
          "Workflow started. See “Workflow drafts and receipts” under “Notifications and receipts”. Reopen the task form to launch again.");
      } else ready = draft.failure?.code === "write_not_submitted" || !!draft.mediaError;
      if (!current()) return;
      if (draft.failure?.code === "workflow_conflict" || draft.failure?.code === "not_found") {
        plan.open = true;
        checks.replaceChildren(targetProblem(draft.failure));
      }
      render();
      offerCandidates();
    }

    function offerCandidates() {
      if (draft.failure?.code === "model_route_failed" && verified && ack.capabilities.includes("profiles")) {
        const { workflow } = verified;
        const failed = draft.failure;
        const token = verification;
        const valid = () => current() && token === verification && draft.failure === failed && !draft.pending && !checking;
        recoveryModels(candidates, valid, async item => {
          if (item.capabilities.host_tasks.state === "blocked" || item.driver === "antigravity") return false;
          const report = await startPreflight(ack, workspace, ref, workflow, item.model);
          return !report.nodes.some(node => node.state === "blocked");
        }, item => {
          const choice = { driver: item.driver, model: item.model, configured: true };
          draft.mainModel = choice;
          draft.edit++;
          const edit = draft.edit;
          delete draft.failure;
          changed(draft);
          void verify().then(() => {
            if (current() && draft.mainModel === choice && draft.edit === edit && ready) void confirm();
          });
        });
      }
    }
    send.onclick = event => {
      if (event.detail > 1) return;
      void confirm();
    };
    submitOnEnter(input, confirm);

    active = { host, draft, current, render, checking: () => attachments.checking, discarded(resetModel) {
      attachments.reset();
      if (resetModel) void verify();
    }, dispose() {
      attachments.reset();
      model?.close();
      host.replaceChildren();
    } };
    render();
    void verify();

    function changeModel(value: WorkflowPick | undefined) {
      if (!current() || draft.pending || completed || draft.failure && uncertain.has(draft.failure.code)) return;
      if (value === undefined) delete draft.mainModel;
      else draft.mainModel = value;
      draft.edit++;
      delete draft.failure;
      changed(draft);
      void verify(false);
    }

    async function verify(refreshModel = true) {
      const token = ++verification;
      const choice = draft.mainModel;
      const valid = () => current() && token === verification && draft.mainModel === choice;
      note = "";
      ready = false;
      checking = true;
      checks.textContent = t("正在核对当前项目的有效版本…", "Checking the effective version for this project…");
      render();
      try {
        const saved = await effective(workspace, ref);
        if (!valid()) return;
        const graph = saved.workflow;
        title?.(graph.display_name);
        if (saved.diagnostic) {
          checks.replaceChildren(workflowProblem({ code: "workflow_conflict" }), element("p", diagnosticText(saved.diagnostic)));
          return;
        }
        if (launchBlocked(workspace, saved)) {
          checks.textContent = t("请先核实未收到回执的预设写入。", "Verify the pending preset write first.");
          return;
        }
        const description = describeGraph(graph, ack.capabilities.includes("core"), ack.capabilities.includes("media"));
        const { overview, supported } = description;
        checks.replaceChildren(overview);
        if (!choice && !graph.nodes.some(node => node.kind === "star" && node.model)) {
          checks.prepend(element("p", automaticStarHint));
        }
        seed = description.seed;
        requiresImageOutput = description.requiresImageOutput;
        if (!model) {
          const star = graph.nodes.find(node => node.kind === "star");
          if (!star) throw { code: "workflow_invalid" };
          model = createWorkflowModelPicker(session, {
            node: star, view: "running", workspace, current, generation: () => draft.edit, value: () => draft.mainModel, change: changeModel,
          });
          modelRow.append(model.row);
        }
        if (refreshModel) await model.refresh();
        if (!valid() || !model.valid() || !supported) return;
        render();
        const result = await startPreflight(ack, workspace, ref, graph, choice?.model);
        if (!valid()) return;
        checks.prepend(startReport(result, graph, description.locate));
        if (result.nodes.some(node => node.state === "blocked")) return;
        if (result.nodes.some(node => node.state === "conditional")) {
          note = t("部分节点需在运行时核实。", "Some nodes need checks at runtime.");
        }
        checkedReport = result;
        checkedModel = choice;
        verified = saved;
        ready = true;
      } catch (error) {
        if (valid()) {
          checks.replaceChildren(targetProblem(error));
          plan.open = true;
        }
      } finally {
        if (current() && token === verification) {
          checking = false;
          plan.open = !ready;
          render();
          if (ready) offerCandidates();
        }
      }
    }
  }

  launchers.set(session, mount);
  return { mount, inline, targets, direct, reset, update, updateBlockers, records, forgetTree,
    onStarted(record: typeof recordStarted) { recordStarted = record; },
    onUse(select: typeof useChain) { useChain = select; } };
}
