import { workflow_preflight, workflow_start } from "./bridge";
import { createMediaPicker, mediaFailure, mediaProblem, stageMedia, uncertainWrites as uncertain, type MediaDraft } from "./media-input";
import type { ThreadSession } from "./session";
import { supportsVideoInput, videoMime } from "./types";
import { element, modelHint } from "./turn";
import type { BridgeError, RequestId, StartTurnResult, WorkflowRef, WorkflowStartParams, WorkflowV1 } from "./types";
import { workflowProblem, workflowReport } from "./workflow-diagnostics";
import { createWorkflowModelPicker } from "./workflow-model-picker";
import type { WorkflowSelection } from "./workflows";
import "./workflow-start.css";

const scopes = { global: "全局", workspace: "工作区", project: "项目" };
const encoder = new TextEncoder();

interface StartDraft {
  workspace: string;
  ref: WorkflowRef;
  input: string;
  mainModel?: string;
  edit: number;
  attachment?: MediaDraft;
  mediaError?: string;
  pending: boolean;
  failure?: BridgeError;
  receipts: (StartTurnResult & { request_id: RequestId; mainModel: string | undefined })[];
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

function inputProblem(input: string) {
  if (/[\uD800-\uDFFF]/u.test(input)) return "正文包含无效的 Unicode 字符。";
  if (!/\P{White_Space}/u.test(input)) return "请填写非空白的任务正文。";
  if (encoder.encode(input).length > 2 ** 20) return "任务正文不能超过 1 MiB。";
  return "";
}

function describeGraph(graph: WorkflowV1, canAnswer: boolean, canDraw: boolean) {
  const overview = element("section");
  const roles = element("ul");
  const gates: string[] = [];
  let seed: { port: string; modality: "image" | "video" } | undefined;
  let requiresImageOutput = false;
  for (const node of graph.nodes) {
    if (node.kind === "human_gate") {
      gates.push(node.node_id);
      continue;
    }
    const ref = node.profile_ref;
    if (!ref) throw { code: "workflow_invalid" };
    const row = element("li", (node.kind === "star" ? "恒星 " : "行星 ") + node.node_id);
    row.append(" · " + scopes[ref.scope] + "模板 " + ref.profile_id, element("code", ref.revision));
    if (node.model) row.append(element("code", "图中指定 " + node.model));
    roles.append(row);
    if (node.kind === "planet" && node.inputs?.some(port => port.modality === "video")) {
      overview.append(element("p", node.node_id + " 接收视频，需要模板允许视频输入，且 Native Gemini 模型开启 videoInput。"));
    }
    for (const port of node.outputs ?? []) {
      if (port.modality === "text") continue;
      const name = node.node_id + "." + port.port_id;
      if (node.kind === "star") {
        if (seed) throw { code: "workflow_invalid" };
        seed = { port: port.port_id, modality: port.modality };
        overview.append(element("p", name + (port.modality === "video"
          ? " 需要一个视频种子。恒星只转交原视频，无需视频理解能力。"
          : " 需要一张图片种子。恒星只转交原图，实际接收图片的行星须支持识图。")));
      } else if (port.modality === "image") {
        requiresImageOutput = true;
        overview.append(element("p", name + " 将请求绘图。该行星需要支持 imageOutput 的 Native Responses 模型和图片输出权限。"));
      } else overview.append(element("p", name + " 只转交本次获准的输入视频。"));
    }
  }
  overview.append(element("p", "将在此项目新建会话。恒星与行星的权限和工作目录不变，启动时冻结群星系统与各节点模板。"));
  if (gates.length) {
    overview.append(element("p", "人工门 · " + gates.join("、") + "。审批时允许表示放行，拒绝表示要求修改。"));
    if (!canAnswer) overview.append(element("p", "本窗口的待项只读，须由有审批权限的其他端处理。", "workflow-start-warning"));
  } else overview.append(element("p", "未设置人工门。"));
  overview.append(roles);
  if (requiresImageOutput && !canDraw) overview.append(element("p", "此图的绘图行星需要 media_output 权限。", "workflow-error"));
  return { overview, seed, requiresImageOutput, supported: !requiresImageOutput || canDraw };
}

function message(draft: StartDraft) {
  if (draft.pending) return "正在等待启动回执，请勿重复提交。";
  if (draft.mediaError) return draft.mediaError;
  const failure = draft.failure;
  if (!failure) return "";
  const info = [failure.code, failure.request_id].filter(Boolean).join(" · ");
  if (uncertain.has(failure.code)) {
    return "启动结果未知。请核实原项目会话或在其他端核实，列表缺项不能证明未启动。核实前请勿重提。\n" + info;
  }
  if (failure.code === "write_not_submitted") {
    return "未投递。请核对连接、图版本和正文。转义后含请求字段的 JSON 载荷也不能超过 1 MiB。\n" + info;
  }
  const hint = modelHint(failure.code);
  if (hint) return "群星系统启动被拒绝。" + hint + "\n" + info;
  const conflict = failure.code === "workflow_conflict" || failure.code === "profile_conflict" || failure.code === "not_found";
  return (conflict ? "上次启动时图或模板已失效，请刷新目录后重选。" : "上次启动被拒绝，请核对后重新打开启动面板。") + "\n" + info;
}

function dialogFor(title: string, host: HTMLElement = document.body) {
  const dialog = element("dialog", "", "workflow-start");
  dialog.setAttribute("aria-label", title);
  const header = element("header", "", "line");
  const close = element("button", "关闭");
  close.onclick = () => dialog.close();
  header.append(element("h2", title), close);
  const body = element("div", "", "workflow-start-body");
  body.tabIndex = 0;
  dialog.append(header, body);
  host.append(dialog);
  dialog.onclose = () => dialog.remove();
  return { dialog, body };
}

export function createWorkflowStart(session: ThreadSession, openTree: (id: string) => void) {
  const drafts = new Map<string, StartDraft>();
  const records = element("button", "群星草稿与回执", "quiet");
  records.setAttribute("aria-haspopup", "dialog");
  records.hidden = true;
  let history: { dialog: HTMLDialogElement; workspace: string; render(): void } | undefined;
  let active: { dialog: HTMLDialogElement; draft: StartDraft; current(): boolean; render(): void } | undefined;

  function entries() {
    return [...drafts.values()].filter(d => d.workspace === session.workspace
      && (d.pending || d.failure || d.input || d.mainModel || d.attachment || d.mediaError || d.receipts.length));
  }

  function reset() {
    active?.dialog.querySelector<HTMLDialogElement>("dialog[open]")?.close();
    active?.dialog.close();
    active = undefined;
  }

  function update() {
    if (active && !active.current()) reset();
    if (history && history.workspace !== session.workspace) history.dialog.close();
    const items = entries();
    records.hidden = !items.length;
    const verify = items.some(d => d.failure && uncertain.has(d.failure.code));
    records.textContent = verify ? "群星启动待核实" : "群星草稿与回执";
  }

  function changed(draft?: StartDraft) {
    if (draft && draft.workspace !== session.workspace) return;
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

  // Still reachable if a template is edited, withdrawn or no longer readable.
  // This is a local draft list, separate from Core's archived conversation.
  records.onclick = () => {
    if (history?.dialog.open || records.hidden) return;
    const { workspace } = session;
    const { dialog, body } = dialogFor("本项目的群星草稿与回执");
    function render() {
      body.replaceChildren(element("p", "仅保留在本窗口。返回群星系统目录重选同一版本可继续编辑。"));
      for (const draft of entries()) {
        const section = element("section");
        section.append(target(draft));
        if (draft.mainModel) section.append(element("p", "草稿主模型 · " + draft.mainModel));
        if (draft.attachment) {
          const { file } = draft.attachment;
          section.append(element("p", (videoMime(file.type) ? "视频" : "图片") + "种子 · " + file.name + " · " + file.size.toLocaleString() + " 字节"));
        }
        if (draft.input) {
          const copy = element("textarea");
          copy.readOnly = true;
          copy.setAttribute("aria-label", "群星系统启动草稿");
          copy.value = draft.input;
          section.append(copy);
        }
        const failure = draft.failure;
        if (message(draft)) section.append(element("p", message(draft), "workflow-start-warning"));
        if (failure && uncertain.has(failure.code)) {
          const confirm = element("button", "已核实原项目或其他端，解除启动锁定");
          confirm.onclick = () => {
            if (!dialog.open || workspace !== session.workspace || draft.failure !== failure) return;
            delete draft.failure;
            changed(draft);
            body.focus();
          };
          section.append(confirm);
        }
        for (const { request_id, tree_id, run_id, mainModel } of draft.receipts) {
          const result = element("div", "", "workflow-start-receipt");
          result.append(element("p", "提交时主模型 · " + (mainModel ?? "继承")),
            element("code", "请求 ID " + request_id), element("code", "树 ID " + tree_id),
            element("code", "首轮 ID " + run_id));
          const follow = element("button", "打开此树");
          follow.onclick = () => {
            if (!dialog.open || session.workspace !== workspace || session.isRemoved(tree_id)) return;
            if (session.connection.status !== "connected") {
              follow.textContent = "请先重新连接";
              return;
            }
            dialog.close();
            openTree(tree_id);
          };
          result.append(follow);
          section.append(result);
        }
        body.append(section);
      }
    }
    history = { dialog, workspace, render };
    dialog.addEventListener("close", () => {
      if (history?.dialog === dialog) history = undefined;
    });
    render();
    dialog.showModal();
    body.focus();
  };

  // The controller returns no generation while a management operation is open.
  function mount(item: WorkflowSelection, actions: HTMLElement, editGeneration: () => number | undefined, dismiss: () => void) {
    const launch = element("button", "运行…");
    launch.setAttribute("aria-haspopup", "dialog");
    actions.append(launch);
    const { connection, workspace } = session;
    if (connection.status !== "connected" || !connection.negotiated.capabilities.includes("workflows_run")
        || !workspace || item.saved.workflow.state !== "active" || item.saved.diagnostic) {
      launch.disabled = true;
      launch.title = !workspace ? "请先打开项目。" : item.saved.workflow.state !== "active" || item.saved.diagnostic
        ? "请选择已启用且无诊断的有效群星系统。" : "本次连接不支持群星系统启动。";
      return;
    }
    const ack = connection.negotiated;
    const ref = { ...item.ref };
    const key = JSON.stringify([workspace, ref.scope, ref.workflow_id, ref.revision]);
    const selected = () => item.current() && session.connection === connection && connection.negotiated === ack
      && ack.capabilities.includes("workflows_read") && ack.capabilities.includes("workflows_run")
      && workspace === session.workspace && workspace === item.workspace && sameRef(item.ref, ref);
    launch.onclick = () => {
      if (!selected() || active?.dialog.open) return;
      if (session.deleteBlocked) {
        launch.textContent = "请先核实删除结果";
        return;
      }
      const version = editGeneration();
      if (version === undefined) {
        launch.textContent = "请先核实管理操作";
        return;
      }
      launch.textContent = "运行…";
      const draft: StartDraft = drafts.get(key) ?? { workspace, ref, input: "", edit: 0, pending: false, receipts: [] };
      drafts.set(key, draft);
      const generation = session.generation;
      const { dialog, body } = dialogFor("运行群星系统", launch.closest<HTMLElement>("#workflows-panel")!);
      const current = () => active?.dialog === dialog && dialog.open && generation === session.generation
        && !session.deleteBlocked && selected() && editGeneration() === version;
      const checks = element("section", "正在核对当前项目的有效版本…");
      checks.setAttribute("role", "status");
      body.append(target(draft), checks);
      const footer = element("footer");
      const label = element("label", "本次任务");
      const input = element("textarea");
      input.autocomplete = "off";
      input.spellcheck = false;
      input.rows = 3;
      input.value = draft.input;
      label.append(input);
      const bar = element("div", "", "line");
      const feedback = element("p");
      feedback.setAttribute("role", "status");
      feedback.tabIndex = 0;
      const send = element("button", "新建并运行", "primary");
      const recheck = element("button", ack.capabilities.includes("workflows_use") ? "重新预检" : "重新核对", "quiet");
      const modelRow = element("div");
      let model: ReturnType<typeof createWorkflowModelPicker> | undefined;
      let verification = 0;
      let checking = false;
      let checkedModel: string | undefined;
      let completed = false;
      let seed: ReturnType<typeof describeGraph>["seed"];
      let requiresImageOutput = false;
      let seedEdit = 0;
      function editSeed() {
        seedEdit++;
        if (draft.mediaError && draft.failure && !uncertain.has(draft.failure.code)) delete draft.failure;
        delete draft.mediaError;
        changed(draft);
      }
      const attachments = createMediaPicker(() => {
        if (!current() || !seed || !ack.capabilities.includes("media_attachments")
            || seed.modality === "video" && !supportsVideoInput(ack)) return;
        const edit = draft.edit;
        const choice = seedEdit;
        return file => {
          if (!current() || edit !== draft.edit || choice !== seedEdit) return;
          draft.attachment = { file, instance: ack.instance_id };
          editSeed();
          input.focus();
        };
      }, () => {
        if (!current()) return;
        delete draft.attachment;
        editSeed();
      }, input);
      bar.append(attachments.pick, feedback, recheck, send);
      footer.append(label, modelRow, attachments.row, bar);
      dialog.append(footer);
      let ready = false;
      let note = "";
      function render() {
        if (input.value !== draft.input) input.value = draft.input;
        const locked = draft.failure && uncertain.has(draft.failure.code);
        const video = seed?.modality === "video";
        const canUpload = video ? supportsVideoInput(ack) : ack.capabilities.includes("media_attachments");
        attachments.pick.hidden = !seed;
        attachments.render(draft.attachment, canUpload && !!seed, !!locked, seed?.modality ?? "image");
        const seedProblem = !seed ? "" : !canUpload
          ? video ? "视频种子需要 media_attachments 和 media_video_input 权限。" : "图片种子需要 media_attachments 权限。"
          : draft.attachment ? mediaProblem(draft.attachment, ack, seed.modality)
          : "请为恒星端口 " + seed.port + (video ? " 选择 MP4 或 WebM，最多 8 MiB、60 秒。" : " 选择 PNG、JPEG 或 WebP 图片，最多 512 KiB。");
        const frozen = draft.pending || !!locked || completed;
        model?.setBusy(frozen);
        recheck.disabled = checking || frozen;
        const modelProblem = draft.mainModel !== undefined && model && !model.valid() ? "本次主模型不可用，请重新核对或恢复继承。" : "";
        const problem = modelProblem || seedProblem || inputProblem(draft.input);
        send.disabled = !ready || checkedModel !== draft.mainModel || frozen || !!problem;
        const status = message(draft);
        feedback.textContent = locked ? status + "\n请在对话区的「群星启动待核实」中核实解锁。"
          : !draft.pending && seedProblem && status && !status.includes(seedProblem) ? seedProblem + "\n" + status
          : status || note || problem || (ready ? "确认后将新建群星系统会话。" : "须先核对上方的启动条件。");
      }
      input.oninput = () => {
        if (!current()) return;
        draft.input = input.value;
        draft.edit++;
        update();
        render();
      };
      recheck.onclick = () => {
        if (!current() || recheck.disabled) return;
        delete draft.failure;
        void verify();
      };
      send.onclick = async () => {
        if (!current() || !ready || draft.pending || send.disabled || inputProblem(draft.input)
            || checkedModel !== draft.mainModel || !model?.valid()) return;
        const edit = draft.edit;
        const attachment = draft.attachment;
        if (!!seed !== !!attachment || (attachment && mediaProblem(attachment, ack, seed?.modality))) return;
        const params: WorkflowStartParams = { workspace, workflow_ref: ref, input: draft.input };
        if (draft.mainModel !== undefined) params.main_model = draft.mainModel;
        const confirmed = () => current() && draft.edit === edit && input.value === params.input
          && draft.attachment === attachment && draft.mainModel === params.main_model && !!model?.valid();
        input.focus();
        draft.pending = true;
        delete draft.failure;
        delete draft.mediaError;
        ready = false;
        changed(draft);
        let request_id = "";
        let result: StartTurnResult;
        if (attachment && seed) {
          try {
            const media_id = await stageMedia(attachment, { workspace }, { ack, current: confirmed }, render);
            params.seed_attachment = { port_id: seed.port, media_id };
          } catch (error) {
            const failure = error as BridgeError;
            const hint = mediaFailure(attachment, failure);
            if (draft.attachment === attachment || attachment.invalid && uncertain.has(failure.code)) {
              draft.mediaError = attachment.invalid || ["附件未就绪，群星系统未投递。", hint, failure.code, failure.request_id].filter(Boolean).join(" · ");
            }
            draft.pending = false;
            ready = true;
            changed(draft);
            return;
          }
        }
        if (!confirmed() || !await model.confirmMain(confirmed) || !confirmed()) {
          draft.pending = false;
          note = "主模型或草稿已变化，或无法核对当前配置。已保留草稿，请重新核对后再启动。";
          changed(draft);
          return;
        }
        try {
          result = await workflow_start({ params, ack, current: confirmed, requiresImageOutput }, id => { request_id = id; });
        } catch (error) {
          draft.failure = error as BridgeError;
          if (attachment && draft.attachment === attachment && !uncertain.has(draft.failure.code)) {
            const hint = mediaFailure(attachment, draft.failure);
            if (attachment.invalid || hint) {
              draft.mediaError = ["群星系统启动被拒绝。", modelHint(draft.failure.code), hint || attachment.invalid, draft.failure.code, draft.failure.request_id].filter(Boolean).join(" · ");
            }
          }
          draft.pending = false;
          ready = draft.failure.code === "write_not_submitted" || !!attachment && !!draft.mediaError;
          changed(draft);
          return;
        }
        // A new edit, even back to the same text, owns its own draft. Never
        // replace a different view or interpret a follow failure as a rejection.
        draft.pending = false;
        const follow = confirmed();
        completed = true;
        if (draft.edit === edit) {
          draft.input = "";
          delete draft.mainModel;
        }
        if (draft.attachment === attachment) delete draft.attachment;
        if (session.isRemoved(result.tree_id)) return changed(draft);
        draft.receipts.unshift({ ...result, request_id, mainModel: params.main_model });
        session.markWorkflowTree(result.tree_id);
        note = "已启动，新草稿已保留。请在对话区查看「群星草稿与回执」，再次启动须重新打开面板。";
        changed(draft);
        if (session.workspace === workspace) session.refreshRoots();
        else void session.loadProjects();
        if (follow && current()) {
          reset();
          dismiss();
          openTree(result.tree_id);
        }
      };

      active = { dialog, draft, current, render };
      dialog.addEventListener("close", () => {
        model?.close();
        if (active?.dialog === dialog) {
          active = undefined;
          if (document.activeElement === document.body) launch.focus();
        }
      });
      dialog.show();
      body.focus();
      render();
      void verify();

      function changeModel(value: string | undefined) {
        if (!current() || draft.pending || completed || draft.failure && uncertain.has(draft.failure.code)) return;
        if (value === undefined) delete draft.mainModel;
        else draft.mainModel = value;
        draft.edit++;
        delete draft.failure;
        update();
        void verify(false);
      }

      async function verify(refreshModel = true) {
        const token = ++verification;
        const choice = draft.mainModel;
        const valid = () => current() && token === verification && draft.mainModel === choice;
        note = "";
        ready = false;
        checking = true;
        checks.textContent = "正在核对当前项目的有效版本…";
        render();
        try {
          const saved = await item.effective();
          if (!valid()) return;
          const graph = saved.workflow;
          if (saved.scope !== ref.scope || saved.revision !== ref.revision || graph.workflow_id !== ref.workflow_id
              || graph.state !== "active" || saved.diagnostic) throw { code: "workflow_conflict" };
          const description = describeGraph(graph, ack.capabilities.includes("human_interactions"), ack.capabilities.includes("media_output"));
          const { overview, supported } = description;
          checks.replaceChildren(overview);
          seed = description.seed;
          requiresImageOutput = description.requiresImageOutput;
          if (!model) {
            const star = graph.nodes.find(node => node.kind === "star");
            if (!star) throw { code: "workflow_invalid" };
            model = createWorkflowModelPicker(session, {
              node: star, view: "running", current, value: () => draft.mainModel, change: changeModel,
            });
            modelRow.append(model.row);
          }
          if (refreshModel) await model.refresh();
          if (!valid() || !model.valid() || !supported) return;
          render();
          if (ack.capabilities.includes("workflows_use")) {
            const status = element("p", "正在逐节点预检…");
            checks.prepend(status);
            const result = await workflow_preflight({
              ack, params: { workspace, workflow_ref: ref, ...(choice === undefined ? {} : { main_model: choice }) },
              expected_node_ids: graph.nodes.map(node => node.node_id),
            });
            if (!valid()) return;
            const blocked = result.nodes.some(node => node.state === "blocked");
            status.textContent = "主模型 · " + (choice ?? "继承") + (blocked
              ? "。有节点未通过预检，请处理后重新预检。" : "。请核对下方各节点条件，实际准入由 Core 确定。");
            checks.append(workflowReport(result, location => {
              if (!valid()) return false;
              reset();
              return item.locate(location);
            }));
            if (blocked) return;
          } else checks.prepend(element("p", "未预检。本次连接不支持群星系统预检，启动时由 Core 核实。", "workflow-start-warning"));
          checkedModel = choice;
          ready = true;
        } catch (error) {
          if (valid()) checks.replaceChildren(workflowProblem(error));
        } finally {
          if (current() && token === verification) {
            checking = false;
            render();
          }
        }
      }
    };
  }

  return { mount, reset, update, records, forgetTree };
}
