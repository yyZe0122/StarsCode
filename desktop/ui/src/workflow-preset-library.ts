import type { WriteGuard } from "./bridge";
import { retainedTargets } from "./edit-queue";
import { presetEdit, presetInput } from "./workflow-preset-draft";
import { applied, interrupted, safeFields, unknownWrite } from "./stars-edits";
import { completedConflict } from "./edit-receipt";
import { readCatalog } from "./model-candidates";
import { t } from "./i18n";
import { permissionCheckHint } from "./profile-presets";
import { layers, profileProblem, sameProfile } from "./profiles";
import { inputProblem, type createWorkflowStart } from "./workflow-start";
import type { ThreadSession } from "./session";
import { iconButton } from "./star-icons";
import { element } from "./turn";
import type { CatalogPage, ProfileScope, WorkflowGetResult } from "./types";
import { workflowDetail } from "./workflow-detail";
import { workflowProblem, workflowReport } from "./workflow-diagnostics";
import { checkPresetStep, createPresetBatch, pendingPresetSteps, presetGuard, presetIssue, type PresetPlan, type Step } from "./workflow-preset-batch";
import { field, presetEditor, presetModel, profileOf, type Task } from "./workflow-preset-editor";
import { submitOnEnter } from "./submit-key";
import { availableWorkflow, findPresetGraphs, type PresetMatch, type PresetUpgrade } from "./workflow-preset-matches";
import { initialReworks } from "./workflow-edges";
import { presetOverview } from "./workflow-preset-overview";
import { readPresetRoles } from "./workflow-preset-roles";
import { presetBudget, type WorkflowPreset } from "./workflow-presets";
import { ownsResource, sameWorkspace, workspaceKey } from "./workflow-workspace";
import "./workflow-preset.css";

type Batch = ReturnType<typeof createPresetBatch>;
export type PresetDraft = { scope: ProfileScope };
const states = {
  reused: t("复用", "Reuse"), created: t("已新建", "Created"), rejected: t("已拒绝", "Rejected"),
  unsubmitted: t("未提交", "Not submitted"), unknown: t("结果未知", "Outcome unknown"),
  conflict: t("原请求已完成，当前版本已变化", "Original request completed, current revision changed"),
};

function button(label: string, click: () => void) {
  const control = element("button", label);
  control.type = "button";
  control.onclick = click;
  return control;
}

function results({ steps, saved, report, error, unresolved }: Batch["result"]) {
  const box = element("section", "", "preset-results");
  for (const step of steps) {
    box.append(element("p", [states[step.state], step.kind === "workflow" ? t("群星", "Workflow") : t("角色", "Role"),
      layers[step.scope], step.id, step.revision, step.code, step.request].filter(Boolean).join(" · ")));
  }
  if (unresolved) {
    box.append(element("p", unknownWrite + " · " + unresolved.request, "workflow-impact"));
  } else if (error?.code === "run_unresolved" && !steps.some(step => step.state === "unknown")) {
    box.append(element("p", t("请回到原项目核实待处理的写入，切勿重提。", "Return to the original project to verify the pending write. Do not retry.")));
  } else if (error?.code === "write_not_submitted") {
    box.append(element("p", t("本次写入未提交，请重新核对目标和权限。", "Write not submitted. Check the target and permissions.")));
  } else if (error && !steps.some(step => step.state === "unknown")) {
    box.append(error.code?.startsWith("profile_") || error.code === "binding_mismatch"
      ? element("p", profileProblem(error), "workflow-error") : workflowProblem(error));
  }
  if (saved) {
    const { workflow_id, display_name, state } = saved.workflow;
    const view = workflowDetail(saved, { scope: saved.scope, revision: saved.revision, workflow_id, display_name, state });
    if (report) view.output.append(workflowReport(report, saved.workflow, view.locate));
    else view.hint.textContent = t("尚未完成预检，请从有效目录核对。", "Preflight incomplete. Check the effective catalog.");
    const detail = element("details");
    detail.append(element("summary", t("查看工作流与预检详情", "Workflow and preflight details")), view.body);
    detail.open = !!report?.nodes.some(row => row.state !== "allowed");
    box.append(detail);
  }
  return box;
}

// On retry only carry forward exact versions, including confirmed creations.
// An observed file never stands in for a missing receipt.
function retain(plan: PresetPlan, previous: PresetPlan, steps: Step[]) {
  plan.id = previous.id;
  plan.name = previous.name;
  for (const [i, role] of plan.roles.entries()) {
    const old = previous.roles[i];
    const step = steps[i];
    role.draft = old.draft;
    if (step?.state === "created") {
      role.selected = role.matches.find(({ ref }) => ref.profile_id === step.id && ref.scope === step.scope && ref.revision === step.revision);
    } else if (step?.state === "conflict") {
      role.selected = undefined;
    } else if (old.selected && old.selected !== "new") {
      const { ref } = old.selected;
      role.selected = role.matches.find(item => sameProfile(item.ref, ref));
    } else {
      role.selected = plan.occupied.has(old.draft.profile_id) ? undefined : old.selected;
    }
  }
}

function workflowRef({ scope, revision, workflow }: WorkflowGetResult) {
  return { scope, workflow_id: workflow.workflow_id, revision };
}

function reuse(template: WorkflowPreset, workspace: string, match: PresetMatch): PresetPlan {
  const { saved, roles } = match;
  return {
    workspace, template, scope: saved.scope, name: saved.workflow.display_name, id: saved.workflow.workflow_id,
    existing: saved, occupied: new Set(),
    roles: roles.map((selected, i) => ({ spec: template.roles[i], matches: [selected], selected, draft: selected.profile })),
  };
}

export function openWorkflowPresets(host: HTMLElement, session: ThreadSession, suspend: () => void,
  finish: (reload: boolean, upgrade?: PresetUpgrade) => void, starts: Pick<ReturnType<typeof createWorkflowStart>, "direct">, onStarted: () => void,
  template: WorkflowPreset, catalog: { scope: ProfileScope; drafts: Map<string, PresetDraft>; written(): void }) {
  const { workspace: original, connection } = session;
  const mode = connection.status === "connected" ? connection.negotiated.mode : undefined;
  const { direct } = starts;
  const root = element("div", "", "workflow-presets");
  const content = element("section", "", "preset-content");
  content.tabIndex = -1;
  const close = iconButton(button("", suspend), "close", t("关闭预览", "Close preview"));
  close.className = "quiet icon preset-close";
  const target = element("div", "", "preset-target");
  root.append(close, target, content);
  host.replaceChildren(root);
  let epoch = 0;
  let closed = false;
  let busy = false;
  let dirty = false;
  let plan: PresetPlan | undefined;
  let batch: Batch | undefined;
  let workspace = direct.targets.usable(original) ? original : "";
  let task: Task = { input: "", edit: 0 };
  let displayed: ReturnType<typeof direct.draftFor> | undefined;
  function displayLaunch(shared?: typeof displayed, reset?: () => void) {
    if (displayed) delete displayed.resetPreset;
    displayed = shared;
    if (shared && reset) shared.resetPreset = () => {
      if (!closed && !busy && task === shared) reset();
    };
  }
  // Only remember the last selected scope here. The shared queue owns the input.
  const draftKey = () => JSON.stringify([mode, workspaceKey(workspace), catalog.scope, template.key]);

  let local = presetEdit(template, workspace, workspace ? catalog.scope : "global", mode);
  function remember() {
    if (!plan || plan.existing || !dirty) return;
    const raw = presetInput(plan, task, batch?.result.steps);
    const { safe, missing } = safeFields(raw);
    local.edit.change(raw, safe, { missing, ...(batch?.result.unresolved && { reason: unknownWrite }) });
  }

  function park() {
    if (dirty && plan && !plan.existing) catalog.drafts.set(draftKey(), { scope: plan.scope });
  }

  function restoreTarget(scope?: ProfileScope) {
    const layer = scope ?? catalog.drafts.get(draftKey())?.scope ?? (workspace ? catalog.scope : "global");
    local = presetEdit(template, workspace, layer, mode);
    const stored = local.restore();
    plan = stored?.plan;
    task = stored?.task ?? { input: "", edit: 0 };
    dirty = !!stored;
    batch = stored?.steps.length ? createPresetBatch(stored.plan, direct.locks, remember, stored.steps) : undefined;
    mountTarget(layer);
    if (batch) review();
    else void prepare(layer, undefined, !!plan);
  }

  function mountTarget(layer = plan?.scope ?? catalog.scope) {
    target.replaceChildren();
    const owner = session.connection;
    if (owner.status !== "connected" || owner.negotiated.mode !== mode
        || !ownsResource(original, catalog.scope, session.workspace)) return;
    const current = () => !closed && !host.closest("[hidden]") && owner === session.connection
      && ownsResource(original, catalog.scope, session.workspace);
    for (const pending of pendingPresetSteps(template, workspace, owner.negotiated)) {
      const parent = presetEdit(template, pending.workspace, pending.scope, mode).restore();
      if (parent?.steps.some(step => step.state === "unknown" && step.request === pending.request)) continue;
      const status = element("p", [unknownWrite, layers[pending.scope], pending.id, pending.request].join(" · "), "workflow-impact");
      const check = button(t("查询原请求回执", "Check original receipt"), () => {
        if (!current() || busy || !target.contains(check)) return;
        const grant = guard(pending.kind);
        if (!grant?.current()) return;
        checkPresetStep(template, pending, grant, direct.locks, outcome => {
          if (!current() || !outcome) return;
          check.remove();
          status.textContent = [outcome.state === "conflict" ? completedConflict : outcome.state === "created" ? applied : interrupted,
            layers[outcome.scope], outcome.id, outcome.revision].filter(Boolean).join(" · ");
        });
      });
      target.append(status, check);
    }
    if (!session.allows("workflow_get")) return;
    // Multiple scopes can each have an independent draft. Never substitute
    // a global draft silently for the explicitly selected project.
    for (const address of retainedTargets("workflow-preset", mode === "persistent")) {
      if (address.id !== template.key || !Object.hasOwn(layers, address.scope)) continue;
      const scope = address.scope as ProfileScope;
      if (!ownsResource(address.workspace, scope, workspace) || sameWorkspace(address.workspace, workspace) && scope === layer) continue;
      target.append(button(t("继续编辑草稿 · ", "Resume draft · ") + layers[scope], () => {
        if (!current() || busy) return;
        park();
        if (!address.workspace) workspace = "";
        restoreTarget(scope);
      }));
    }
    target.append(direct.targets.controls(workspace, content, current, path => {
      if (!current() || busy) return;
      if (sameWorkspace(path, workspace)) {
        mountTarget();
        return;
      }
      const saved = batch?.result.saved ?? plan?.existing;
      if (saved) {
        leave();
        direct.use(workflowRef(saved), path, saved.workflow.display_name);
        return;
      }
      const focus = path && (target.contains(document.activeElement) || document.activeElement === document.body);
      park();
      workspace = path;
      restoreTarget();
      if (focus) target.querySelector("select")?.focus();
    }));
  }

  function copyTask(target: Task) {
    target.input = task.input;
    if (task.mainModel) target.mainModel = task.mainModel;
    target.edit++;
  }

  function guard(kind?: Step["kind"]) {
    if (session.connection.status !== "connected" || session.connection.negotiated.mode !== mode
        || !ownsResource(original, catalog.scope, session.workspace)) return;
    const token = epoch;
    return presetGuard(session, () => token === epoch && !closed && host.isConnected && !host.hidden
      && (!workspace || direct.targets.usable(workspace)), kind);
  }
  function release() {
    park();
    displayLaunch();
    ++epoch;
    closed = true;
    host.replaceChildren();
  }
  function leave() {
    if (closed || blocked()) return;
    release();
    finish(!!batch);
  }
  function blocked() {
    return busy || !!batch?.result.unresolved;
  }
  function showTask() {
    if (!task.input) return;
    const input = element("textarea");
    input.readOnly = true;
    input.value = task.input;
    content.append(field(t("已保留的任务", "Saved task draft"), input));
  }

  async function prepare(scope: ProfileScope = workspace ? catalog.scope : "global", selected?: PresetMatch | "new", retry = false) {
    if (closed || blocked()) return;
    const token = ++epoch;
    const grant = guard();
    content.replaceChildren(...presetOverview(template));
    if (!grant?.current()) {
      content.append(element("p", workspace ? t("请回到原项目并连接具备角色和工作流读取权限的 Core。", "Return to the project and connect with role and workflow read access.")
        : t("需要角色和工作流读取权限。", "Role and workflow read access required.")));
      return;
    }
    const status = element("p", t("正在核对工作流和角色…", "Checking workflows and roles…"), "workflow-muted");
    status.setAttribute("role", "status");
    content.append(status);
    try {
      const { ids, matches, upgrades } = await findPresetGraphs(session, grant, template, workspace);
      if (!grant.current()) return;
      const notices = upgrades.map(upgrade => {
        const { saved } = upgrade;
        const { default_node_retries: retries, max_reworks_per_edge: cap, max_total_attempts: total } = template.limits;
        const returns = cap ? ` · ${t("返工", "Reworks")} ${initialReworks(template)}–${cap}` : "";
        const notice = element("div", "", "preset-upgrade");
        notice.append(element("strong", [layers[saved.scope], saved.workflow.workflow_id, saved.revision.slice(0, 12)].join(" · ")),
          element("p", presetBudget(template, saved.workflow).summary),
          element("p", t(`预设有新版推荐预算（重试 ${retries}${returns} · 总额 ${total}）`,
            `Updated preset budget available (Retries ${retries}${returns} · Total ${total})`)));
        if (sameWorkspace(workspace, original) && session.allows("workflow_save")) {
          const locked = () => direct.writePending(workspace, saved) || direct.locked(direct.draftFor(workspace, workflowRef(saved)));
          const review = () => {
            if (!grant.current() || blocked() || !session.allows("workflow_save") || locked()) return;
            release();
            finish(false, upgrade);
          };
          const update = button(t("更新预算…", "Update budget…"), () => {
            if (!grant.current() || blocked()) return;
            review();
          });
          update.disabled = locked();
          notice.append(update);
          if (update.disabled) notice.append(element("p", t("请先核实待处理的回执。", "Verify pending receipts first.")));
        }
        return notice;
      });
      const previous = retry ? plan : undefined;
      const last = batch?.result.steps.at(-1);
      const saved = previous?.existing;
      const version = saved ? workflowRef(saved) : retry && last?.state === "created"
        ? { scope: last.scope, workflow_id: last.id, revision: last.revision } : selected && selected !== "new" ? workflowRef(selected.saved) : undefined;
      let match: PresetMatch | undefined;
      if (version) {
        match = matches.find(({ saved }) => saved.scope === version.scope && saved.workflow.workflow_id === version.workflow_id && saved.revision === version.revision);
        if (!match) throw { code: "workflow_conflict" };
      }
      const choice = element("div", "", "preset-match line");
      if (matches.length) {
        const chooser = element("select");
        chooser.setAttribute("aria-label", t("匹配的星链", "Matching chains"));
        for (const [i, { saved, automatic }] of matches.entries()) {
          const { display_name, workflow_id } = saved.workflow;
          const sameName = matches.some(other => other.saved !== saved && other.saved.workflow.display_name === display_name);
          chooser.append(new Option([display_name, sameName && layers[saved.scope], sameName && workflow_id !== display_name && workflow_id,
            !automatic && t("需核对角色", "Check roles")].filter(Boolean).join(" · "), String(i)));
        }
        if (match) chooser.value = String(matches.indexOf(match));
        function choose(value: PresetMatch | "new") {
          if (blocked() || !grant?.current()) return;
          park();
          if (value === "new" && local.edit.read()) return restoreTarget(scope);
          plan = batch = undefined;
          task = { input: "", edit: 0 };
          dirty = false;
          void prepare(scope, value);
        }
        const use = button(t("直接使用", "Use existing"), () => choose(matches[Number(chooser.value)]));
        const copy = button(t("另建副本", "Create a copy"), () => choose("new"));
        choice.append(element("strong", t("已有匹配星链", "Matching chain found")));
        if (matches.length > 1) choice.append(chooser);
        else if (!matches[0].automatic) choice.append(element("span", t("需核对角色", "Check roles")));
        choice.append(use, copy);
        if (!match && !previous && !selected) {
          const preview = element("div", "", "preset-overview");
          const show = () => {
            const match = matches[Number(chooser.value)];
            preview.replaceChildren(...presetOverview(template, reuse(template, workspace, match), grant.ack));
            if (matches.length > 1) preview.querySelector("h3")!.remove();
          };
          chooser.onchange = show;
          show();
          content.replaceChildren(...notices, preview, choice);
          return;
        }
        if (match) choice.replaceChildren(copy);
        copy.hidden = !match;
      }
      let next: PresetPlan;
      if (match) {
        next = reuse(template, workspace, match);
        const shared = direct.draftFor(workspace, workflowRef(match.saved));
        if (previous && !previous.existing
            && shared !== task && !direct.locked(shared) && !shared.input && !shared.mainModel) {
          copyTask(shared);
          direct.changed(shared);
          local.edit.discard();
          catalog.drafts.delete(draftKey());
        }
        task = shared;
        dirty = false;
      } else {
        const available = await availableWorkflow(workspace, scope, grant.current, ids, template.name);
        const roles = await readPresetRoles(session, grant.ack, grant.current, template, scope, workspace);
        next = { template, name: matches.length ? available.id : template.name, workspace, scope, id: available.id, workflowIds: available.occupied, ...roles };
        if (previous) retain(next, previous, batch?.result.steps ?? []);
        else if (plan && !plan.existing && plan.scope !== scope) {
          next.id = plan.id;
          for (const [i, role] of next.roles.entries()) {
            const old = plan.roles[i];
            if (old.selected !== "new") continue;
            role.draft = old.draft;
            role.selected = "new";
          }
        }
      }
      if (!grant.current()) return;
      const page = grant.ack.capabilities.includes("profiles") ? await readCatalog("running", grant.current).catch(() => undefined) : undefined;
      if (!grant.current()) return;
      plan = next;
      batch = undefined;
      if (dirty && !previous) { remember(); mountTarget(next.scope); }
      edit(next, grant, page, matches.length ? choice : undefined);
      content.prepend(...notices);
    } catch (error) {
      if (!grant.current()) return;
      content.replaceChildren(...presetOverview(template), workflowProblem(error));
      showTask();
      content.append(button(t("重试", "Retry"), () => void prepare(scope, selected, retry)));
    } finally {
      if (token === epoch && !grant.current()) review();
    }
  }

  function edit(draft: PresetPlan, grant: WriteGuard, page?: CatalogPage, choice?: HTMLElement) {
    const { ack } = grant;
    const overview = element("div", "", "preset-overview");
    const input = element("textarea");
    input.rows = 3;
    input.autocomplete = "off";
    input.spellcheck = false;
    input.placeholder = t("描述目标、范围和期望的结果…", "Describe the goal, scope and expected outcome…");
    input.value = task.input;
    const status = element("p", "", "preset-status");
    status.setAttribute("role", "status");
    const cost = element("span", "", "workflow-muted");
    const footer = element("footer");
    const enable = button(t("创建星链", "Create chain"), () => void submit(false));
    const run = button(draft.existing ? t("启动任务 →", "Start task →") : t("创建并运行", "Create and run"), () => void submit(true));
    run.className = "primary";
    footer.append(cost);
    if (!draft.existing) footer.append(enable);
    footer.append(run);
    let shared = draft.existing && direct.draftFor(draft.workspace, workflowRef(draft.existing));
    function change() {
      if (!grant.current()) return;
      task.edit++;
      dirty = !shared;
      if (shared) direct.changed(shared);
      else remember();
      refresh();
    }
    let advanced = presetEditor(draft, grant, page, task, change);
    displayLaunch(shared, () => {
      if (!grant.current() || plan !== draft) return;
      input.value = task.input;
      const fields = presetEditor(draft, grant, page, task, change);
      advanced.replaceWith(fields);
      advanced = fields;
      refresh();
    });
    const scope = element("select");
    for (const [value, name] of Object.entries(layers)) {
      if (draft.workspace || value === "global") scope.append(new Option(name, value));
    }
    scope.value = draft.scope;
    scope.onchange = () => {
      if (!grant.current() || busy) return;
      park();
      const next = scope.value as ProfileScope;
      local = presetEdit(template, workspace, next, mode);
      if (local.edit.read()) return restoreTarget(next);
      dirty = true;
      void prepare(next, "new");
    };
    const destination = field(t("创建范围", "Create in"), scope);
    destination.hidden = !!draft.existing;
    function runProblem() {
      if (!direct.targets.usable(draft.workspace) || !session.allows("workflow_start")) {
        return t("可先创建星链。运行前请选择可用的工作目录。", "You can create the chain now. Choose a working folder before running.");
      }
      if (session.deleteBlocked) return t("请先核实删除结果。", "Verify the deletion first.");
      if (!ack.capabilities.includes("workflows")) return t("缺预检权限，可仅启用。手动运行请到「我的星链」。",
        "No preflight access. Use My chains to run manually.");
      return presetModel(profileOf(draft.roles[0]), task, grant, page).problem || inputProblem(task.input);
    }
    function refresh() {
      if (busy) return;
      const issue = !grant.current() ? t("请重新核对连接。", "Check the connection again.") : presetIssue(draft, ack);
      const problem = runProblem();
      const locked = shared && direct.locked(shared);
      input.readOnly = advanced.inert = !!locked;
      enable.disabled = !!issue || !!locked;
      run.disabled = enable.disabled || !!problem;
      const checked = !draft.existing && draft.roles.every(role => profileOf(role).permission_ceiling.includes("mcp"));
      status.textContent = locked ? direct.message(shared!) + t(" 请在「通知与回执」中核实解锁。", " Check the result under Notifications and receipts.")
        : issue || (problem && (task.input || problem !== inputProblem("")) ? problem : checked ? permissionCheckHint : "");
      const reason = shared ? shared.local.read()?.reason : local.edit.read()?.reason ?? local.edit.problem();
      if (reason && !locked) status.textContent = [status.textContent, reason].filter(Boolean).join(" · ");
      const automatic = !task.mainModel && profileOf(draft.roles[0]).binding.slot;
      cost.textContent = automatic ? t("运行按用量计费，自动选模可能额外计费。", "Usage fees apply. Automatic selection may cost extra.")
        : t("运行按用量计费。", "Usage fees apply when running.");
      overview.replaceChildren(...presetOverview(template, draft, ack));
    }
    input.oninput = () => {
      if (!grant.current()) return;
      task.input = input.value;
      change();
    };
    const label = field(t("本次任务", "Task for this run"), input);
    const matches = choice ? [choice] : [];
    content.replaceChildren(overview, ...matches, destination, label, advanced, status, footer);
    run.title = run.textContent + " (Enter)";
    submitOnEnter(input, () => { if (!run.disabled) void submit(true); });
    refresh();

    async function submit(launch: boolean) {
      if (content.inert || busy || !grant.current() || plan !== draft || shared && direct.locked(shared)
          || presetIssue(draft, ack) || input.value !== task.input || (launch ? runProblem() : draft.existing)) return;
      // Saving a new chain copies the task into a different draft with its own edit counter.
      const submitted = task;
      const edit = submitted.edit;
      const catalogAccess = ack.capabilities.includes("profiles");
      const text = task.input;
      const modelChoice = task.mainModel;
      const model = presetModel(profileOf(draft.roles[0]), task, grant, page);
      const current = () => grant.current() && !host.closest("[hidden]") && !!host.closest('#catalog[data-view="chains"]')
        && plan === draft && submitted.edit === edit && input.value === text
        && !presetIssue(draft, ack) && (!launch || catalogAccess === ack.capabilities.includes("profiles") && !session.deleteBlocked && ack.capabilities.includes("workflows") && (!modelChoice || ack.capabilities.includes("workflows")));
      busy = target.inert = true;
      enable.disabled = run.disabled = true;
      advanced.inert = true;
      scope.disabled = true;
      if (choice) choice.inert = true;
      status.textContent = t("正在核对…", "Checking…");
      dirty = !shared;
      const action = batch = createPresetBatch(draft, direct.locks, remember);
      remember();
      try {
        if (launch && (!await model.confirmMain(current) || !current())) {
          action.result.error = { code: "binding_mismatch" };
          return;
        }
        await action.confirm({ ack, current }, modelChoice?.model, () =>
          session.connection.status === "connected" && session.connection.negotiated === ack);
        if (action.result.steps.some(step => step.state === "created")) catalog.written();
        const { saved, report, error } = action.result;
        if (!saved) return;
        if (!shared) {
          shared = direct.draftFor(draft.workspace, workflowRef(saved), ack.mode);
          if (direct.locked(shared) || shared.input || shared.mainModel) return;
          copyTask(shared);
          task = shared;
          direct.changed(shared);
          local.edit.discard();
          catalog.drafts.delete(draftKey());
        }
        dirty = false;
        if (!launch || error || !current() || !report || report.nodes.some(row => row.state === "blocked")) return;
        const conditional = report.nodes.some(row => row.state === "conditional");
        status.textContent = conditional
          ? t("预检有条件，实际准入由 Core 核实。", "Conditional preflight. Core will verify admission.")
          : t("预检通过，正在启动…", "Preflight passed. Starting…");
        if (conditional) content.append(results(action.result));
        await direct.run(shared, draft.workspace, { ack, current }, report, model.confirmMain, () => {
          busy = false;
          release();
          onStarted();
        });
        if (current() && shared.failure?.code === "model_route_failed") {
          busy = false;
          leave();
          direct.use(workflowRef(saved), workspace, saved.workflow.display_name);
        }
      } finally {
        busy = target.inert = false;
        if (!closed) review();
      }
    }
  }

  function review() {
    ++epoch;
    const draft = plan;
    const active = batch;
    const pending = active?.result.unresolved;
    target.inert = busy;
    content.replaceChildren(element("h3", template.name));
    if (busy) {
      content.append(element("p", t("正在等待回执…", "Waiting for a receipt…")));
      return;
    }
    const readable = guard()?.current();
    const unavailable = workspace
      ? t("预设操作已保留。请重新连接并回到具备读取权限的原项目。", "Preset action retained. Reconnect and return to the original project with read access.")
      : t("全局预设操作已保留。请使用具备读取权限的连接核实。", "Global preset action retained. Connect with read access to verify it.");
    if (active && pending) {
      // A narrower read grant covers only the original step and its receipt.
      const grant = guard(pending.kind);
      if (grant?.current()) {
        content.append(results(readable ? active.result : { ...active.result, steps: [pending] }));
        if (readable) showTask();
        if (active.result.steps.some(step => step.state === "unknown" && step.request === pending.request)) {
          content.append(button(t("查询原请求回执", "Check original receipt"), () => {
            if (!grant.current() || busy) return;
            active.checkUnknown(grant, () => {
              if (!closed && batch === active) review();
            });
          }));
        } else content.append(element("p", t("请从原预设核实待处理的写入。", "Open the original preset to verify its write.")));
      } else content.append(element("p", unavailable));
      content.append(button(t("暂时收起", "Hide for now"), suspend));
      return;
    }
    if (!readable) {
      content.append(element("p", unavailable));
      return;
    }
    const saved = active?.result.saved ?? draft?.existing;
    const shared = saved && direct.draftFor(workspace, workflowRef(saved));
    displayLaunch(shared, review);
    const locked = shared && direct.locked(shared);
    if (active) {
      const { report, saved, error } = active.result;
      if (saved && !error && !locked) {
        const blocked = report?.nodes.some(node => node.state === "blocked");
        const note = blocked ? t("工作流已启用，预检未通过。请核对下方节点。", "Enabled, but preflight blocked the run. Check the nodes below.")
          : shared?.receipts.length ? t("可在群星草稿与回执中查看已启动的会话。", "See Workflow drafts and receipts for previous runs.")
          : t("工作流已启用，未启动任务。", "Workflow enabled. No task started.");
        content.append(element("p", note));
      }
      content.append(results(active.result));
    }
    if (shared && direct.message(shared)) content.append(element("p", direct.message(shared), "workflow-error"));
    showTask();
    if (locked) content.append(element("p", t("请在「通知与回执」中核实解锁。", "Check the result under Notifications and receipts.")));
    else content.append(button(t("重新核对", "Review again"), () => void prepare(draft?.scope, undefined, true)));
    if (saved && !locked && workspace) content.append(button(t("使用此星链 →", "Use this chain →"), () => {
      if (!guard()?.current() || blocked()) return;
      leave();
      direct.use(workflowRef(saved), workspace, saved.workflow.display_name);
    }));
  }

  restoreTarget();
  return {
    update() {
      if (closed) return;
      mountTarget();
      if (!busy && !batch) {
        void prepare(plan?.scope, undefined, true);
        return;
      }
      if (batch) {
        delete batch.result.report;
      }
      review();
    },
    dismiss() {
      if (closed) return true;
      if (busy) return false;
      release();
      return true;
    },
  };
}
