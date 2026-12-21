import { t, locale } from "./i18n";
import { effortLabel } from "./effort";
import { verifyOfficialEffort, type EffortSource } from "./official-effort";
import { iconButton } from "./star-icons";
import { failureCapsule, failureOf, failureSlot } from "./failure";
import { get_turn_handoff, prepare_handoff, type WriteGuard } from "./bridge";
import { sharedBrowser, updateSharedReceipts } from "./shared-context";
import { questionDigest, sameSelection, supportsShared } from "./shared-wire";
import { confirmation, matchesReceipt, nextPreparation, observeReceipt, type PreparedTransfer } from "./handoff-recovery";
import { importPreview, importStatus } from "./handoff-import";
import { continuityDetails } from "./handoff-capabilities";
import { handoffHistory, receiptHint } from "./handoff-history";
import { createChoice } from "./choice";
import { loadedTurns } from "./output";
import type { ThreadSession } from "./session";
import { choices, element, handoffBinding, overrides, modelHint, permissionSummary, resumeCheckUnavailable, writeError, type Draft, type HandoffRequest } from "./turn";
import { maxHandoffBytes } from "./types";
import type { BridgeError, HandoffContext, HandoffSelection, PreparedHandoff, RootView, RunParams, StartTurnParams, TurnHandoff } from "./types";

function binding(title: string, selection: HandoffSelection) {
  const box = element("section");
  const fields = element("dl", "", "fields");
  for (const [label, value] of [
    [t("后端", "Driver"), selection.driver], [t("提供方", "Provider"), selection.provider], [t("模型", "Model"), selection.model], [t("职责", "Role"), selection.role],
    [t("权限规则摘要", "Permission rule summary"), permissionSummary(selection.permission_rules)],
    [t("权限位", "Permission bits"), String(selection.effective_permission)], [t("后端引用", "Driver reference"), selection.backend_ref ?? t("尚未创建", "Not created yet")],
  ]) fields.append(element("dt", label), element("dd", value));
  box.append(element("h3", title), fields);
  return box;
}

function metadata(record: PreparedHandoff | TurnHandoff) {
  const { source, target, base_seq, bytes, sha256, confirmation_sha256 } = record;
  const bindings = element("div", "", "bindings");
  bindings.append(binding(t(`原绑定 · 序号 #${source.seq}`, `Source binding · Sequence #${source.seq}`), source.selection), binding(t("接手方", "Handoff target"), target));
  const size = bytes.toLocaleString(locale);
  const hashes = element("p", t(`树头 #${base_seq} · 确认材料 ${size} 字节\n材料 SHA-256  ${sha256}\n确认 SHA-256  ${confirmation_sha256}`,
    `Tree head #${base_seq} · Reviewed material ${size} bytes\nMaterial SHA-256  ${sha256}\nConfirmation SHA-256  ${confirmation_sha256}`));
  if (!("state" in record) || !record.import) return [bindings, hashes];
  const { model, result } = record.import;
  const route = model ? t(`预定压缩模型 ${model}`, `Planned compression model ${model}`) : t("预定本地精简", "Planned local compaction");
  const outcome = [route, importStatus(record)];
  if (result) outcome.push(result.attempted ? t("已调用压缩模型", "Compression model called")
    : t("未调用压缩模型", "No compression model call"), t("成品 SHA-256  ", "Final SHA-256  ") + result.sha256);
  return [bindings, hashes, element("p", outcome.join("\n"), "handoff-route")];
}

const encoder = new TextEncoder();

function byteCount(bytes: number) {
  const count = `${bytes.toLocaleString(locale)} / ${maxHandoffBytes.toLocaleString(locale)}`;
  return t(`${count} 字节 · `, `${count} bytes · `);
}

function validBody(body: string, bytes: number) {
  return bytes <= maxHandoffBytes && /\P{White_Space}/u.test(body) && !/[\uD800-\uDFFF]/u.test(body);
}

function matches(record: PreparedHandoff, root: RootView, { prepare, expected }: HandoffRequest) {
  const { source, target, body, bytes, base_seq } = record;
  return prepare.tree_id === root.tree_id && (!expected || record.plan?.reason === expected)
    && (expected !== "resume_unavailable" || record.plan?.action === "replace" && record.continuity?.resume.state === "blocked"
      && sameSelection({ ...target, backend_ref: root.selection.backend_ref! }, root.selection))
    && (!root.effort_locked || !record.plan)
    && base_seq === root.head_seq && BigInt(source.seq) > 0n && BigInt(source.seq) <= BigInt(base_seq)
    && sameSelection(source.selection, root.selection)
    && (record.plan?.action === "resume" || !target.backend_ref) && target.driver === prepare.driver && target.model === prepare.model
    && target.provider === prepare.model.split("/", 1)[0] && target.role === root.selection.role
    && (!prepare.mode || target.requested_mode === prepare.mode)
    && (target.requested_mode !== "plan" || target.effective_mode === "plan")
    && validBody(body, bytes) && bytes === encoder.encode(body).length
    && /^[0-9a-f]{64}$/.test(record.sha256) && /^[0-9a-f]{64}$/.test(record.confirmation_sha256);
}

export class EffortUnavailable extends Error {}

export async function prepareTransfer(request: HandoffRequest, root: RootView, guard: WriteGuard, body?: string,
  source?: EffortSource): Promise<PreparedTransfer> {
  if (!await verifyOfficialEffort(guard, { ...request.prepare, source }) || !guard.current()) {
    throw new EffortUnavailable(t("未能核实目标模型的推理强度。请核对模型或重新选择强度。",
      "Could not verify the target model’s effort. Check the model or reselect the effort."));
  }
  const context = request.context ?? (supportsShared(guard.ack) ? await questionDigest(request.input) : undefined);
  const params = { ...request.prepare, ...(context && { context }), ...(body !== undefined && { body }) };
  const record = await prepare_handoff({ params, ...guard });
  if (!guard.current() || !matches(record, root, request)) throw new Error(t("交接与当前绑定、目标或树头不符，请重新核实会话。",
    "The handoff does not match the current binding, target or tree head. Recheck the conversation."));
  // A plain probe can return a restricted draft. Only a validated plan
  // authorizes forwarding context with the confirmation.
  return record.plan && context ? { record, context } : { record };
}

export function transferTarget({ input, prepare }: HandoffRequest): StartTurnParams {
  const { tree_id, ...target } = prepare;
  return { ...target, input, session_id: tree_id };
}

export function createHandoff(session: ThreadSession, inputField: HTMLTextAreaElement,
  submit: (params: StartTurnParams, transfer: HandoffRequest) => void, currentHash: () => string | undefined,
  recover: (error: unknown) => boolean) {
  const details = element("button", t("查询交接记录", "Look up handoff"), "quiet");
  const materials = element("button", t("管理本对话共享内容", "Manage shared context for this chat"), "quiet");
  materials.setAttribute("aria-haspopup", "dialog");
  materials.hidden = true;
  let active: { card: HTMLElement; valid: () => boolean; refresh: (compacted: boolean) => void; close: () => void; preview: boolean } | undefined;

  function negotiated() {
    const { connection } = session;
    if (!session.workflowTree && connection.status === "connected" && connection.negotiated.capabilities.includes("core")) {
      return connection.negotiated;
    }
  }

  function open(title: string, preview = false) {
    const { generation, root, workspace } = session;
    const ack = negotiated();
    if (!ack || !root) return;
    const instance = ack.instance_id;
    if (active) {
      active.card.focus({ preventScroll: true });
      return;
    }
    const card = element("dialog", "", "handoff");
    card.setAttribute("aria-label", title);
    const header = element("div", "", "line");
    const close = iconButton(element("button", "", "quiet"), "close", t("关闭", "Close"));
    header.append(element("h2", title), close);
    card.append(header);
    document.body.append(card);
    const page = {
      root, card, preview,
      valid: () => active?.card === card && card.open && card.isConnected && negotiated() === ack && ack.instance_id === instance
        && session.generation === generation && session.workspace === workspace
        && session.selectedTree === root.tree_id && session.root?.run_id === root.run_id,
      refresh(_compacted: boolean) {},
      close() {
        if (active?.card !== card) return;
        const restore = page.valid();
        active = undefined;
        card.querySelectorAll<HTMLDialogElement>("dialog[open]").forEach(child => child.close());
        card.close();
        if (restore && document.activeElement === document.body) inputField.focus({ preventScroll: true });
        card.remove();
      },
    };
    active = page;
    close.onclick = page.close;
    card.oncancel = event => {
      event.preventDefault();
      page.close();
    };
    close.autofocus = true;
    card.showModal();
    return page;
  }

  function update(compacted: boolean, profiled: boolean) {
    updateSharedReceipts(session);
    const state = session.root?.handoff_state;
    const ack = negotiated();
    materials.hidden = !session.root || !!session.root.archived_at || session.worktreeCleaned || profiled || !ack || !supportsShared(ack);
    materials.disabled = !session.caughtUp || session.deleteBlocked;
    details.hidden = !session.root || session.workflowTree;
    details.disabled = !negotiated();
    const label = state ? handoffBinding(state) : t("查询交接记录", "Look up handoff");
    if (details.textContent !== label) details.textContent = label;
    if (!active) return;
    if (active.valid()) active.refresh(compacted);
    else active.close();
  }

  materials.onclick = () => {
    const ack = negotiated();
    if (materials.hidden || materials.disabled || !ack || !supportsShared(ack)) return;
    const page = open(materials.textContent!);
    if (!page) return;
    const valid = page.valid;
    const browser = sharedBrowser(session, page.root, { ack, current: () => page.valid() });
    page.valid = () => valid() && !materials.hidden && (session.root === page.root || browser.pinning())
      && session.caughtUp && !session.deleteBlocked && supportsShared(ack);
    page.refresh = () => {
      if (session.root === page.root) return;
      page.root = session.root!;
      browser.syncPin(page.root);
    };
    page.card.append(browser);
  };

  function preview(request: HandoffRequest, draft: Draft, initial?: PreparedTransfer, quick = false) {
    if (draft.attachment || session.deleteBlocked) return;
    if (active && !active.preview) active.close();
    const page = open(t("交接预览", "Handoff preview"), true);
    if (!page) return;
    const { root, card, valid } = page;
    const { prepare, input } = request;
    const ack = negotiated()!;
    const grants = JSON.stringify(ack);
    const { head_seq, run_id } = root;
    const agent = session.currentAgent;
    const source = structuredClone(root.selection);
    const revision = draft.revision;
    const edits = { ...draft.edits };
    const effort = draft.effort;
    // Every new event replaces the projection view. An edit also has a new
    // identity, even if the user changes a field back to its original value.
    page.valid = () => valid() && session.root === root && session.caughtUp && !draft.attachment && !session.deleteBlocked
      && prepare.workspace === session.workspace && prepare.tree_id === root.tree_id
      && root.run_id === run_id && root.head_seq === head_seq && sameSelection(root.selection, source)
      && (request.expected !== "resume_unavailable" || agent === session.currentAgent)
      && JSON.stringify(ack) === grants && !draft.sending && draft.unresolvedAt === undefined
      && draft.revision === revision && draft.effort === effort && prepare.effort === effort?.value
      && draft.edits.input === edits.input && draft.edits.input?.value === input && choices.every((key) => draft.edits[key] === edits[key]);
    if (!page.valid() || initial && !matches(initial.record, root, request)) return page.close();

    const info = element("div");
    const label = element("label");
    const caption = element("span");
    const editor = element("textarea");
    editor.rows = 7;
    editor.autocomplete = "off";
    editor.spellcheck = false;
    label.append(caption, editor);
    label.hidden = true;
    const status = element("p", "", "feedback");
    const problem = failureSlot();
    status.setAttribute("role", "status");
    const actions = element("div", "", "line handoff-actions");
    const refresh = element("button", t("重新准备", "Prepare again"));
    const confirm = element("button", t("确认交接并发送", "Confirm handoff and send"), "primary");
    actions.append(refresh, confirm);
    const route = element("p", "", "handoff-route");
    route.append(element("bdi", root.selection.model), " → ", element("strong", prepare.driver + " · " + prepare.model));
    if (ack?.capabilities.includes("core")) {
      route.append(" · ", prepare.effort ? effortLabel(prepare.driver, prepare.effort) : t("默认强度", "Default effort"));
    }
    const details = element("details");
    details.append(element("summary", t("工作区、权限与交接详情", "Workspace, permissions and handoff details")),
      element("p", t(`工作区 ${prepare.workspace}\n树 ID ${root.tree_id}\n上一轮 ID ${root.run_id}`,
        `Workspace ${prepare.workspace}\nTree ID ${root.tree_id}\nPrevious turn ID ${root.run_id}`)), info);
    const contextArea = element("div");
    const outcome = element("p", "", "handoff-reason");
    const scope = element("p", "", "handoff-scope");
    const method = element("p");
    scope.hidden = method.hidden = true;
    const material = element("details", "", "handoff-material");
    material.append(element("summary", t("查看与编辑交接正文", "View and edit handoff text")), label);
    material.hidden = true;
    material.open = !quick;
    const previous = element("details");
    previous.hidden = true;
    const cancel = element("button", t("取消", "Cancel"), "quiet");
    cancel.onclick = page.close;
    actions.prepend(cancel);
    card.append(route, outcome, scope, method, details, contextArea, previous, material, status, problem.host,
      element("h3", t("下一轮任务", "Next task")), element("p", input, "sent"), actions);

    let prepared: PreparedTransfer | undefined;
    let selection: HandoffContext | undefined;
    let edited = false;
    let custom = false;
    let original = request.editedBody;
    let loading = false;
    let version = 0;
    function edit() {
      problem.show();
      ++version;
      edited = true;
      loading = false;
      contextArea.replaceChildren();
      info.replaceChildren();
      scope.hidden = method.hidden = true;
      outcome.textContent = t("已修改材料，原预览失效。", "Material edited. The previous preview has expired.");
      confirm.disabled = true;
      const bytes = encoder.encode(editor.value).length;
      refresh.disabled = !validBody(editor.value, bytes);
      status.textContent = byteCount(bytes) + (refresh.disabled
        ? t("请填写非空白 UTF-8 正文且不要超过字节上限。", "Enter nonblank UTF-8 text within the byte limit.")
        : t("支持 Markdown 代码块和命令。请重新准备，删改编号引用将排除原片段。", "Code fences and commands are allowed. Prepare again. Editing a numbered quote excludes the original fragment."));
    }
    editor.oninput = edit;

    const display = (result: PreparedTransfer) => {
      prepared = result;
      selection = undefined;
      edited = false;
      const { record, context } = result;
      const { plan } = record;
      info.replaceChildren(element("h3", t("本轮交接能力", "Handoff capabilities for this turn")),
        element("p", continuityDetails(record.continuity), "handoff-capabilities"), ...metadata(record));
      contextArea.replaceChildren();
      const replace = plan?.action === "replace";
      confirm.className = replace && !quick ? "warning" : "primary";
      confirm.textContent = replace ? t("继续切换并发送", "Switch and send") : t("确认交接并发送", "Confirm handoff and send");
      caption.textContent = replace ? t("确认材料（可编辑）", "Material to review and edit") : t("交接正文", "Handoff text");
      const reason = plan?.reason === "resume_unsupported" ? resumeCheckUnavailable : modelHint(plan?.reason);
      const replacement = plan?.reason === "resume_unavailable"
        ? t("本轮未发送。无法恢复原会话。即使使用同一模型，确认后也将新开后端线程。",
          "Nothing was sent. The original session cannot resume. Confirm to start a new backend thread, even with the same model.")
        : reason + t(" 确认后，接手方将新开后端线程。", " Confirm to start a new thread on the target backend.");
      outcome.textContent = replace ? replacement + t("当前 StarsCode 对话保留。取消会保留草稿，不发送。",
        " This StarsCode chat stays intact. Cancel to keep your draft unsent.")
        : plan?.action === "resume" ? t("发送前核实原线程末轮，仅补充选定的资料。", "Verify the original thread’s last turn before sending the selected context.")
        : t("确认后将在目标后端新建会话。", "Confirmation starts a conversation on the target driver.");
      method.hidden = !replace;
      method.textContent = replace ? importPreview(plan.import!) : "";
      scope.hidden = !plan;
      if (plan && context) {
        const area = element("div", "", "shared-plan");
        const { skipped, omitted_count: omitted } = plan;
        const refs = plan.import?.refs ?? plan.sent;
        const selected = replace ? t(`导入范围 ${refs.length} 片`, `${refs.length} fragments for compaction`)
          : t(`发送 ${refs.length}`, `${refs.length} to send`);
        scope.textContent = selected + t(` · 排除 ${skipped.length} · 省略 ${omitted}`,
          ` · ${skipped.length} excluded · ${omitted} omitted`);
        const items = element("details");
        items.append(element("summary", t("按目标查看与选排资料", "Review and choose context for this target")));
        const selectedLabel = replace ? t("纳入压缩", "Included for compaction") : t("将发送", "Will send");
        for (const [title, list] of [[selectedLabel, refs], [t("签收后持续排除", "Stay excluded after delivery"), skipped]] as const) {
          if (list.length) items.append(element("code", title + " · " + list.join("  ")));
        }
        const current = () => page.valid() && prepared === result && !edited && !loading;
        items.ontoggle = () => {
          if (!items.open || !current() || items.querySelector(".shared-browser")) return;
          const { driver, model, requested_mode } = record.target;
          items.append(sharedBrowser(session, root, { ack, current }, {
            target: { driver, model, action: plan.action, mode: requested_mode }, context, plan, overrides: overrides(prepare),
            onChange(next) {
              selection = next;
              editor.readOnly = confirm.disabled = true;
              refresh.disabled = false;
              refresh.classList.toggle("warning", custom);
              refresh.textContent = custom ? t("按选排重建，替换手改文字", "Rebuild and replace custom text") : t("重新准备", "Prepare again");
              status.textContent = t("上方为旧预览。重建保留删项，手改原稿可复制。", "The preview above is outdated. Rebuilding keeps exclusions. Custom text remains available to copy.");
            },
          }));
        };
        const recall = record.continuity?.context_recall.state;
        area.append(element("p", recall === "blocked"
          ? t("接手方本轮不能查回省略的资料。需要的内容请在发送前选入。若不希望后续查回，请明确排除。",
            "The recipient cannot recall omitted context this turn. Include what it needs before sending. Explicitly exclude anything to withhold from future recall.")
          : recall === "allowed" ? t("接手方本轮可查回省略的资料。若不想提供，请明确排除。",
            "The recipient can recall omitted context this turn. Explicitly exclude anything you want to withhold.")
          : t("支持查回的主 Agent 仍可检索省略的资料。若不想提供，请明确排除。",
            "The main agent may retrieve omitted context if supported. Exclude fragments to withhold them.")), items);
        contextArea.append(area);
      }
      // Preserve the exact wire bytes, including line endings normalized by the textarea.
      editor.value = record.body;
      previous.hidden = !original || original === record.body;
      if (!previous.hidden) {
        const copy = element("textarea");
        copy.readOnly = true;
        copy.value = original!;
        copy.setAttribute("aria-label", t("手改原稿", "Previous edits"));
        previous.replaceChildren(element("summary", t("查看手改原稿（仅供复制，不会自动发送）", "Previous edits for copying only. They won’t be sent automatically.")), copy);
      }
      editor.scrollTop = 0;
      material.hidden = label.hidden = editor.readOnly = confirm.disabled = false;
      refresh.disabled = true;
      refresh.classList.remove("warning");
      refresh.textContent = t("重新准备", "Prepare again");
      status.textContent = byteCount(record.bytes) + t("修改正文后须重新准备。", "Prepare again after editing the text.");
    }

    const load = async () => {
      if (loading || refresh.disabled || !page.valid()) return;
      const rev = ++version;
      const current = () => page.valid() && rev === version;
      loading = editor.readOnly = confirm.disabled = refresh.disabled = true;
      contextArea.inert = true;
      status.textContent = t("正在准备交接…", "Preparing handoff…");
      problem.show();
      try {
        const body = edited ? editor.value : undefined;
        const context = selection ?? prepared?.context;
        const next = context ? { ...request, context } : request;
        const result = await prepareTransfer(next, root, { ack, current }, body, effort?.source);
        if (!current()) return;
        if (selection && custom) original = prepared?.record.body;
        custom = edited || original === result.record.body;
        display(result);
        if (body !== undefined && body !== result.record.body) status.textContent = byteCount(result.record.bytes)
          + t("Core 已补充正文，请重新核对完整内容。", "Core added text. Review the entire message again.");
      } catch (error) {
        if (!current()) return;
        if (!edited && recover(error)) {
          page.close();
          return;
        }
        const hint = !label.hidden && (error as BridgeError | null)?.code === "invalid_handoff"
          ? t("请保留完整编号块或整块删除，媒体提示也计入正文上限。", "Keep or remove entire numbered blocks. The limit includes media notices.") : "";
        status.textContent = t("准备失败 · ", "Preparation failed · ") + [writeError(error).message, hint].filter(Boolean).join(" · ");
        problem.show(failureOf(error));
        refresh.disabled = false;
      } finally {
        if (current()) {
          loading = contextArea.inert = false;
          editor.readOnly = !!selection;
        }
      }
    }
    refresh.onclick = load;
    confirm.onclick = event => {
      if (event.detail > 1 || confirm.disabled || loading || edited || selection || !prepared || !page.valid()
        || !matches(prepared.record, root, request)) return;
      const params = { ...transferTarget(request), handoff: confirmation(prepared, prepared.record.plan?.action === "replace") };
      page.close();
      submit(params, nextPreparation(request, prepared, custom));
    };
    if (initial) display(initial);
    else void load();
  }

  function lookup(run?: string) {
    if (session.deleteBlocked) return;
    details.closest<HTMLElement>(":popover-open")?.hidePopover();
    const page = open(t("交接记录 · 只读", "Handoff record · Read-only"));
    if (!page) return;
    const { root, card } = page;
    const ack = negotiated()!;
    const form = element("form", "", "line");
    const current = element("button", t("查看当前轮", "View current turn"));
    current.type = "button";
    const id = element("input");
    id.placeholder = t("指定轮次 ID", "Turn ID");
    id.setAttribute("aria-label", t("指定交接轮次 ID", "Turn ID for handoff lookup"));
    id.autocomplete = "off";
    id.spellcheck = false;
    const choice = createChoice({
      label: t("选择已加载轮次", "Choose loaded turn"), value: () => "",
      items: () => loadedTurns(session, true), current: page.valid,
      onPick(value) {
        id.value = value;
        id.dispatchEvent(new Event("input"));
        void read(value);
      },
    });
    form.append(current, choice.root, id, element("button", t("只读查询", "Look up")));
    const scope = element("p");
    const result = element("div");
    result.setAttribute("role", "status");
    card.append(element("p", t(`树 ID ${root.tree_id}。查询不会改变当前轮次或下一轮选择。`,
      `Tree ID ${root.tree_id}. This lookup leaves the current turn and next-turn settings unchanged.`)), form, scope, result);
    let query: RunParams | undefined;
    let observed = root.handoff_state;
    let observedRun = root.state;
    const read = async (run_id: string) => {
      if (!page.valid()) return;
      const params = { tree_id: root.tree_id, run_id };
      const head = session.root!.head_seq;
      const current = () => query === params && page.valid() && session.root?.head_seq === head;
      query = params;
      scope.textContent = `${run_id === root.run_id ? t("当前轮", "Current turn") : t("指定轮（只读）", "Specified turn (read-only)")} · ${run_id}`;
      result.replaceChildren(t("正在读取交接详情…", "Loading handoff details…"));
      try {
        const record = await get_turn_handoff({ params, ack, current });
        if (!current()) return;
        const expected = currentHash();
        if (run_id === root.run_id && (!record ? !!session.root!.handoff_state
          : supportsShared(ack) ? !observeReceipt(session.root!, record, expected)
          : !matchesReceipt(session.root!, record, undefined, false) || expected && expected !== record.confirmation_sha256)) {
          throw new Error(t("回执与当前交接不符，请重新核实。", "Receipt does not match the current handoff. Check again."));
        }
        if (!record) return result.replaceChildren(t("普通轮次，无交接记录。", "Regular turn, no handoff."));
        const effective = record.effective_binding;
        const applied = record.state === "applied";
        if (!sameSelection(effective.selection, applied ? record.target : record.source.selection)) {
          throw new Error(t("交接状态与生效绑定不符。", "Handoff status does not match the active binding."));
        }
        handoffHistory.get(session)?.received(run_id, record);
        const hint = receiptHint(record);
        result.replaceChildren(element("h3", handoffBinding(record.state) + t(" · 序号 #", " · Sequence #") + effective.seq),
          ...(hint ? [element("p", hint, "handoff-reason")] : []),
          ...metadata(record));
      } catch (error) {
        if (query !== params || !page.valid()) return;
        if (!current()) return result.replaceChildren(t("会话已更新，请重新查询。", "Conversation updated. Look up the record again."));
        result.replaceChildren(t("读取失败 · ", "Could not load · ") + writeError(error).message);
        const failure = failureOf(error);
        if (failure) result.append(failureCapsule(failure));
      }
    };
    page.refresh = compacted => {
      const state = session.root!.handoff_state;
      if (state === observed && observedRun === session.root!.state && !compacted) return;
      observed = state;
      observedRun = session.root!.state;
      if (query?.run_id === root.run_id) void read(root.run_id);
    };
    id.oninput = () => {
      query = undefined;
      scope.textContent = "";
      result.replaceChildren();
      id.setCustomValidity("");
    };
    current.onclick = () => {
      id.value = "";
      id.setCustomValidity("");
      void read(root.run_id);
    };
    form.onsubmit = (event) => {
      event.preventDefault();
      const run = id.value.trim();
      if (/^[0-9a-f]{32}$/.test(run)) void read(run);
      else {
        id.setCustomValidity(t("请输入 32 位小写十六进制轮次 ID。", "Enter a 32-digit lowercase hexadecimal turn ID."));
        id.reportValidity();
      }
    };
    if (run) id.value = run;
    void read(run ?? root.run_id);
  }
  details.onclick = () => lookup();

  return { update, preview, details, lookup, materials, invalidate: () => active?.close(), get reviewing() { return active?.preview === true; } };
}
