import type { WriteGuard } from "./bridge";
import { readCatalog } from "./model-candidates";
import { t } from "./i18n";
import { permissionCheckHint } from "./profile-presets";
import { layers, profileProblem, sameProfile } from "./profiles";
import { inputProblem, type createWorkflowStart } from "./workflow-start";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { CatalogPage, ProfileScope, WorkflowGetResult } from "./types";
import { workflowDetail } from "./workflow-detail";
import { workflowProblem, workflowReport } from "./workflow-diagnostics";
import { createPresetBatch, presetGuard, presetIssue, type PresetPlan, type Step } from "./workflow-preset-batch";
import { field, presetEditor, presetModel, profileOf, type Task } from "./workflow-preset-editor";
import { starIcon } from "./star-icons";
import { availableWorkflow, findPresetGraphs, type PresetMatch, type PresetUpgrade } from "./workflow-preset-matches";
import { initialReworks } from "./workflow-edges";
import { presetOverview } from "./workflow-preset-overview";
import { readPresetRoles } from "./workflow-preset-roles";
import { presetBudget, workflowPresets, type WorkflowPreset } from "./workflow-presets";
import { sameWorkspace } from "./workflow-workspace";
import "./workflow-preset.css";

type Batch = ReturnType<typeof createPresetBatch>;
const states = {
  reused: t("复用", "Reuse"), created: t("已新建", "Created"), rejected: t("已拒绝", "Rejected"),
  unsubmitted: t("未提交", "Not submitted"), unknown: t("结果未知", "Outcome unknown"),
};

function button(label: string, click: () => void) {
  const control = element("button", label);
  control.type = "button";
  control.onclick = click;
  return control;
}

function results({ steps, saved, report, error, unresolved, evidence }: Batch["result"]) {
  const box = element("section", "", "preset-results");
  for (const step of steps) {
    box.append(element("p", [states[step.state], step.kind === "workflow" ? t("群星", "Workflow") : t("角色", "Role"),
      layers[step.scope], step.id, step.revision, step.code, step.request].filter(Boolean).join(" · ")));
  }
  if (unresolved) {
    box.append(element("p", t("结果未知，请勿重提。重读只反映当前文件，不能补回丢失的回执。请求 ID ",
      "Unknown outcome. Do not resubmit. Reloading shows the current file only, not the missing receipt. Request ID ") + unresolved.request, "workflow-impact"));
    if (evidence) {
      for (const view of ["physical", "effective"] as const) {
        const row = evidence[view];
        const label = view === "physical" ? t("原物理层", "Original scope") : t("当前有效", "Effective now");
        box.append(element("p", label + " · " + (row ? [layers[row.scope], row.state, row.revision].join(" · ") : t("不存在", "Absent"))));
      }
    }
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
  for (const [i, role] of plan.roles.entries()) {
    const old = previous.roles[i];
    const step = steps[i];
    role.draft = old.draft;
    if (step?.state === "created") {
      role.selected = role.matches.find(({ ref }) => ref.profile_id === step.id && ref.scope === step.scope && ref.revision === step.revision);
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
  finish: (reload: boolean, upgrade?: PresetUpgrade) => void, starts: Pick<ReturnType<typeof createWorkflowStart>, "direct">, onStarted: () => void, quick?: WorkflowPreset) {
  const { workspace: original } = session;
  const { direct } = starts;
  const root = element("div", "", "workflow-presets");
  const list = element("nav", "", "preset-list");
  list.setAttribute("aria-label", t("内置预设", "Built-in presets"));
  const content = element("section", "", "preset-content");
  content.tabIndex = -1;
  const discard = element("div", "", "preset-discard");
  discard.hidden = true;
  root.append(list, content, discard);
  host.replaceChildren(root);
  let template = quick ?? workflowPresets[0];
  list.hidden = !!quick;
  let epoch = 0;
  let closed = false;
  let suspended = false;
  let busy = false;
  let dirty = false;
  let plan: PresetPlan | undefined;
  let batch: Batch | undefined;
  let task: Task = { input: quick ? direct.textFor(original) : "", edit: 0 };

  function copyTask(target: Task) {
    target.input = task.input;
    if (task.mainModel) target.mainModel = task.mainModel;
    target.edit++;
  }

  function guard(kind?: Step["kind"]) {
    if (!sameWorkspace(original, session.workspace)) return;
    const token = epoch;
    return presetGuard(session, () => token === epoch && !closed && !suspended && host.isConnected && !host.hidden, kind);
  }
  function release() {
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
  function askDiscard(next: () => void) {
    const keep = button(t("继续编辑", "Keep editing"), () => {
      discard.hidden = true;
      content.hidden = false;
      content.focus();
    });
    const drop = button(t("放弃草稿", "Discard draft"), () => {
      if (discard.hidden || blocked()) return;
      dirty = false;
      discard.hidden = true;
      content.hidden = false;
      next();
    });
    drop.className = "danger";
    discard.replaceChildren(element("p", t("放弃未保存的预设更改？已建项会保留。", "Discard unsaved changes? Completed saves will remain.")), keep, drop);
    discard.hidden = false;
    content.hidden = true;
    keep.focus();
  }
  const icons = ["activity", "issues", "settings", "workflow", "planet", "license"] as const;
  const buttons = workflowPresets.map((item, i) => {
    const pick = button("", () => {
      if (item === template || blocked() || closed || suspended) return;
      const select = () => {
        template = item;
        plan = batch = undefined;
        task = { input: "", edit: 0 };
        void prepare();
        pick.focus();
      };
      if (dirty) askDiscard(select);
      else select();
    });
    pick.append(starIcon(icons[i]), element("span", item.name));
    list.append(pick);
    return pick;
  });
  function controls() {
    buttons.forEach((pick, i) => {
      pick.setAttribute("aria-pressed", String(template === workflowPresets[i]));
      pick.disabled = blocked();
    });
  }
  list.onkeydown = event => {
    const i = buttons.indexOf(event.target as HTMLButtonElement);
    if (i < 0 || event.isComposing) return;
    const index = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1
      : ["ArrowDown", "ArrowRight"].includes(event.key) ? (i + 1) % buttons.length
      : ["ArrowUp", "ArrowLeft"].includes(event.key) ? (i + buttons.length - 1) % buttons.length : -1;
    if (index < 0) return;
    event.preventDefault();
    buttons[index].focus();
    buttons[index].click();
  };

  function showTask() {
    if (!task.input) return;
    const input = element("textarea");
    input.readOnly = true;
    input.value = task.input;
    content.append(field(t("已保留的任务", "Saved task draft"), input));
  }

  async function prepare(scope: ProfileScope = "global", selected?: PresetMatch | "new", retry = false) {
    if (closed || blocked()) return;
    const token = ++epoch;
    const grant = guard();
    controls();
    content.replaceChildren(...presetOverview(template));
    if (!grant?.current()) {
      content.append(element("p", original ? t("请回到原项目并连接具备角色和工作流读取权限的 Core。", "Return to the project and connect with role and workflow read access.")
        : t("打开项目后即可启用或运行。", "Open a project to enable or run this preset.")));
      return;
    }
    const { workspace } = session;
    const status = element("p", t("正在核对工作流和角色…", "Checking workflows and roles…"), "workflow-muted");
    status.setAttribute("role", "status");
    content.append(status);
    try {
      const { ids, matches, upgrades } = await findPresetGraphs(session, grant, template);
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
        if (quick) notice.append(element("p", t("在星链工作流的内置预设中核对更新。", "Review the update in Built-in presets under Chains.")));
        else if (session.allows("workflow_save")) {
          const locked = () => direct.writePending(workspace, saved) || direct.locked(direct.draftFor(workspace, workflowRef(saved)));
          const review = () => {
            if (!grant.current() || blocked() || !session.allows("workflow_save") || locked()) return;
            release();
            finish(false, upgrade);
          };
          const update = button(t("更新预算…", "Update budget…"), () => {
            if (!grant.current() || blocked()) return;
            if (dirty) askDiscard(review);
            else review();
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
      } else if (!previous && !selected && matches.length === 1 && matches[0].automatic) match = matches[0];
      const chooser = element("select");
      const multiple = matches.length > 1 && !version && !previous && !selected;
      if (multiple) chooser.append(new Option(t("请选择一份…", "Select one…"), ""));
      for (const [i, { saved, automatic }] of matches.entries()) {
        chooser.append(new Option([layers[saved.scope], saved.workflow.display_name, saved.workflow.workflow_id,
          saved.revision.slice(0, 12), !automatic && t("需核对角色", "Check roles")].filter(Boolean).join(" · "), String(i)));
      }
      chooser.append(new Option(t("另建工作流", "Create a new workflow"), "new"));
      const chosen = match ? String(matches.indexOf(match)) : multiple ? "" : "new";
      chooser.value = chosen;
      chooser.onchange = () => {
        const value = chooser.value;
        if (!value || !grant.current() || busy) return;
        chooser.value = chosen;
        const change = () => {
          plan = batch = undefined;
          task = { input: "", edit: 0 };
          void prepare(scope, value === "new" ? "new" : matches[Number(value)]);
        };
        if (dirty) askDiscard(change);
        else change();
      };
      const choice = field(t("已有工作流", "Existing workflows"), chooser);
      if (multiple) {
        content.replaceChildren(...notices, ...presetOverview(template), choice);
        return;
      }
      let next: PresetPlan;
      if (match) {
        next = reuse(template, workspace, match);
        const shared = direct.draftFor(workspace, workflowRef(match.saved));
        if ((quick || previous && !previous.existing) && shared !== task && !direct.locked(shared) && !shared.input && !shared.mainModel) {
          copyTask(shared);
          direct.changed(shared);
        }
        task = shared;
        dirty = false;
      } else {
        const available = await availableWorkflow(workspace, scope, grant.current, ids, template.name);
        const roles = await readPresetRoles(session, grant.ack, grant.current, template, scope);
        next = { template, name: template.name, workspace, scope, id: available.id, workflowIds: available.occupied, ...roles };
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
    const enable = button(t("仅启用", "Enable only"), () => void submit(false));
    const run = button(draft.existing ? t("启动任务 →", "Start task →") : t("启用并启动 →", "Enable and start →"), () => void submit(true));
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
      refresh();
    }
    const advanced = presetEditor(draft, grant, page, task, change, scope => {
      if (!grant.current() || busy) return;
      dirty = true;
      void prepare(scope, "new");
    });
    if (choice) advanced.querySelector("summary")!.after(choice);
    function runProblem() {
      if (session.deleteBlocked) return t("请先核实删除结果。", "Verify the deletion first.");
      if (!ack.capabilities.includes("workflows")) return t("缺预检权限，可仅启用。手动运行请到「我的工作流」。",
        "No preflight access. Use My workflows to run manually.");
      return presetModel(profileOf(draft.roles[0]), task, grant, page).problem || inputProblem(task.input);
    }
    function refresh() {
      if (busy) return;
      const issue = !grant.current() ? t("请重新核对连接。", "Check the connection again.") : presetIssue(draft, ack);
      const problem = runProblem();
      const locked = shared && direct.locked(shared);
      enable.disabled = !!issue || !!locked;
      run.disabled = enable.disabled || !!problem;
      const checked = !draft.existing && draft.roles.every(role => profileOf(role).permission_ceiling.includes("mcp"));
      status.textContent = locked ? direct.message(shared!) + t(" 请在「通知与回执」中核实解锁。", " Check the result under Notifications and receipts.")
        : issue || (problem && (task.input || problem !== inputProblem("")) ? problem : checked ? permissionCheckHint : "");
      const automatic = !task.mainModel && profileOf(draft.roles[0]).binding.slot;
      cost.textContent = automatic ? t("运行按用量计费，自动选模可能额外计费。", "Usage fees apply. Automatic selection may cost extra.")
        : t("运行按用量计费。", "Usage fees apply when running.");
      overview.replaceChildren(...presetOverview(template, draft, ack));
      if (choice && !draft.existing) overview.append(element("p", t("高级选项中可手选已有工作流，请核对角色与权限。",
        "Select an existing workflow in Advanced options after checking its roles and permissions."), "workflow-muted"));
    }
    input.oninput = () => {
      if (!grant.current()) return;
      task.input = input.value;
      if (quick) direct.remember(original, task.input);
      change();
    };
    const label = field(t("本次任务", "Task for this run"), input);
    if (quick) {
      const details = element("details");
      details.append(element("summary", t("运行计划与角色", "Plan and roles")), overview, advanced);
      content.replaceChildren(label, status, footer, details);
      input.onkeydown = event => {
        if (event.ctrlKey && event.key === "Enter" && !event.isComposing && event.keyCode !== 229) {
          event.preventDefault();
          if (!event.repeat && !run.disabled) void submit(true);
        }
      };
    } else content.replaceChildren(overview, label, advanced, status, footer);
    refresh();

    async function submit(launch: boolean) {
      if (busy || !grant.current() || plan !== draft || shared && direct.locked(shared)
          || presetIssue(draft, ack) || input.value !== task.input || (launch ? runProblem() : draft.existing)) return;
      // Saving a new chain copies the task into a different draft with its own edit counter.
      const submitted = task;
      const edit = submitted.edit;
      const catalogAccess = ack.capabilities.includes("profiles");
      const text = task.input;
      const choice = task.mainModel;
      const model = presetModel(profileOf(draft.roles[0]), task, grant, page);
      const current = () => grant.current() && !host.closest("[hidden]") && (!!quick || !!host.closest('#catalog[data-view="chains"]'))
        && plan === draft && submitted.edit === edit && input.value === text
        && !presetIssue(draft, ack) && (!launch || catalogAccess === ack.capabilities.includes("profiles") && !session.deleteBlocked && ack.capabilities.includes("workflows") && (!choice || ack.capabilities.includes("workflows")));
      busy = true;
      controls();
      enable.disabled = run.disabled = true;
      advanced.inert = true;
      status.textContent = t("正在核对…", "Checking…");
      const action = batch = createPresetBatch(draft, direct.locks);
      try {
        if (launch && (!await model.confirmMain(current) || !current())) {
          action.result.error = { code: "binding_mismatch" };
          return;
        }
        await action.confirm({ ack, current }, choice?.model);
        const { saved, report, error } = action.result;
        if (!saved) return;
        if (!shared) {
          shared = direct.draftFor(draft.workspace, workflowRef(saved));
          if (direct.locked(shared) || shared.input || shared.mainModel) return;
          copyTask(shared);
          task = shared;
          direct.changed(shared);
        }
        dirty = false;
        if (!launch || error || !current() || !report || report.nodes.some(row => row.state === "blocked")) return;
        const conditional = report.nodes.some(row => row.state === "conditional");
        status.textContent = conditional
          ? t("预检有条件，实际准入由 Core 核实。", "Conditional preflight. Core will verify admission.")
          : t("预检通过，正在启动…", "Preflight passed. Starting…");
        if (conditional) content.append(results(action.result));
        await direct.run(shared, { ack, current }, report, model.confirmMain, () => {
          busy = false;
          release();
          onStarted();
        });
        if (current() && shared.failure?.code === "model_route_failed") {
          busy = false;
          leave();
          direct.use(workflowRef(saved));
        }
      } finally {
        busy = false;
        if (!closed && !suspended) review();
      }
    }
  }

  async function verify(active: Batch, grant: WriteGuard) {
    if (busy || !grant.current()) return;
    busy = true;
    controls();
    let problem: HTMLElement | undefined;
    try {
      await active.checkUnknown(grant);
    } catch (error) {
      if (grant.current()) problem = workflowProblem(error);
    }
    busy = false;
    if (!closed && !suspended) {
      review();
      if (problem) content.append(problem);
    }
  }

  function review() {
    ++epoch;
    controls();
    const draft = plan;
    const active = batch;
    const pending = active?.result.unresolved;
    content.replaceChildren(element("h3", template.name));
    if (busy) {
      content.append(element("p", t("正在等待回执…", "Waiting for a receipt…")));
      return;
    }
    const readable = guard()?.current();
    const unavailable = t("预设操作已保留。请重新连接并回到具备读取权限的原项目。",
      "Preset action retained. Reconnect and return to the original project with read access.");
    if (active && pending) {
      // Bind both buttons to this view and its read grant. A narrower grant
      // may verify its own file, but cannot expose the task or other steps.
      const grant = guard(pending.kind);
      if (grant?.current()) {
        content.append(results(readable ? active.result : { ...active.result, steps: [pending] }));
        if (readable) showTask();
        content.append(button(t("重读原目标", "Reload original target"), () => void verify(active, grant)));
        if (active.result.evidence) content.append(button(t("已核实当前文件", "Verified current files"), () => {
          if (busy || !grant.current()) return;
          active.acknowledge();
          review();
        }));
      } else content.append(element("p", unavailable));
      content.append(button(t("暂时收起", "Hide for now"), suspend));
      content.focus();
      return;
    }
    if (!readable) {
      content.append(element("p", unavailable));
      return;
    }
    const saved = active?.result.saved ?? draft?.existing;
    const shared = saved && direct.draftFor(session.workspace, workflowRef(saved));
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
    else content.append(button(t("保留草稿，重新核对", "Keep draft and review"), () => void prepare(draft?.scope, undefined, true)));
    if (saved && !locked) content.append(button(t("使用此星链 →", "Use this chain →"), () => {
      if (!guard()?.current() || blocked()) return;
      leave();
      direct.use(workflowRef(saved));
    }));
    if (saved && !quick) content.append(button(t("返回目录", "Back to catalog"), leave));
    content.focus();
  }

  void prepare();
  return {
    get retained() { return blocked() || dirty || !!batch; },
    get suspended() { return suspended; },
    update() {
      if (closed) return;
      if (!busy && !batch && !suspended) {
        void prepare(plan?.scope, undefined, true);
        return;
      }
      if (batch) {
        delete batch.result.report;
        delete batch.result.evidence;
      }
      if (!suspended) review();
    },
    resume() {
      if (closed || host.hidden || !suspended) return;
      root.hidden = suspended = false;
      review();
    },
    dismiss() {
      if (closed || suspended) return true;
      if (batch?.result.unresolved) {
        ++epoch;
        root.hidden = suspended = true;
        delete batch.result.evidence;
        content.replaceChildren();
        return true;
      }
      if (busy) return false;
      if (dirty) {
        askDiscard(leave);
        return false;
      }
      release();
      return true;
    },
  };
}
