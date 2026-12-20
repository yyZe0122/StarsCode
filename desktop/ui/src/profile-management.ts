import { supportsMethod } from "./protocol-helpers";
import { t } from "./i18n";
import { profile_get, profile_save, type WriteGuard } from "./bridge";
import type { EditContext } from "./edit-queue";
import { completedConflict } from "./edit-receipt";
import { applied, conflict, interrupted, originalReceipt, overrides, pauseConflict, privateDraft, readBack, refused, resourceKey, safeFields,
  templateEdit, unknownWrite } from "./stars-edits";
import { verifyProfile } from "./profile-bindings";
import { createProfileEditor, type ProfileDraft, type RoleInput } from "./profile-editor";
import { automaticHint } from "./profile-models";
import { kindNames, limits } from "./profile-presets";
import { profileModelLabels, profileUsesAntigravity, usesProfileCandidates } from "./profile-types";
import type { ProfileDetail } from "./profiles";
import { canManageRoles, showRoleCheck } from "./role-choice";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import { ownsResource } from "./workflow-workspace";
import type {
  BridgeError, GetCommandReceiptParams, ProfileGetResult, ProfileScope, ProfileV1, ProfileWriteReceipt,
} from "./types";
import "./profile-management.css";

const labels = { create: t("新建", "Create"), save: t("编辑", "Edit"), restore: t("恢复启用", "Reactivate") };
const layers = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };
export type ProfileAction = keyof typeof labels;

interface Management extends WriteGuard {
  panel: HTMLElement;
  session: ThreadSession;
  action: ProfileAction;
  workspace: string;
  scope: ProfileScope;
  item: ProfileDetail | undefined;
  draft: ProfileDraft;
  sameDirectory: () => boolean;
  pending: (id: string) => boolean;
  onWritten: (receipt: ProfileWriteReceipt) => void;
  describe: (item: ProfileDetail) => HTMLElement;
  problem: (error: unknown) => string;
  suspend: (text: string, focus: boolean) => void;
  finish: (reload: boolean, focus: boolean, result?: { profile_id: string; summary: string }) => void;
}

function expands(before: ProfileV1, after: ProfileV1) {
  return after.mode === "agent" && before.mode !== "agent"
    || before.role === "explore" && after.role !== "explore"
    || before.worktree === "isolated" && after.worktree !== "isolated"
    || after.permission_ceiling.some(permission => !before.permission_ceiling.includes(permission))
    || after.input_modalities.some(type => !before.input_modalities.includes(type))
    || after.output_modalities.some(type => !before.output_modalities.includes(type));
}

function impact(action: ProfileAction, archived: boolean) {
  switch (action) {
    case "restore": return t("将此归档版本恢复为启用状态，可能遮蔽下层同 ID 的模板。",
      "This reactivates the archived version and may override a template with the same ID in a lower scope.");
    case "save": return archived ? t("更改后仍为归档状态。需要启用时请单独恢复。",
      "This template will stay archived. Restore it separately to activate it.") : t("将替换此层模板的全部字段。", "This replaces all fields of the template in this scope.");
    case "create": return t("仅在此层没有同 ID 文件时新建，已有模板不会被覆盖。",
      "Creates a template only if this scope has no file with the same ID. Existing templates are preserved.");
  }
}

export function openProfileManagement(options: Management) {
  const { panel, session, action, scope, workspace, ack, item, describe, problem } = options;
  const instance = ack.instance_id;
  const dialog = element("dialog", "", "profile-management");
  const heading = element("h2");
  heading.id = "profile-management-title";
  dialog.setAttribute("aria-labelledby", heading.id);
  const body = element("div", "", "profile-management-body");
  body.tabIndex = 0;
  const identity = element("dl", "", "fields");
  const warning = element("p", "", "profile-impact");
  const models = element("div", "", "profile-models");
  const status = element("p", "", "profile-write-status");
  status.tabIndex = -1;
  status.setAttribute("role", "status");
  const comparison = element("section", "", "profile-comparison");
  const roleCheck = element("section", "", "profile-write-status");
  roleCheck.hidden = true;
  const buttons = element("div", "", "line profile-management-buttons");
  dialog.append(heading, body, buttons);
  panel.append(dialog);

  let closed = false;
  let epoch = 0;
  const available = () => !closed && dialog.open && options.current() && ack.instance_id === instance
    && session.connection.status === "connected" && session.connection.negotiated === ack
    && supportsMethod(ack, "profile_save");
  type Raw = RoleInput | { rename: string };
  const { draft } = options;
  const sourceID = item?.ref.profile_id ?? "";
  const draftId = action === "save" ? "" : action === "restore" ? "restore" :
    JSON.stringify([draft.kind, draft.draftId ?? (draft.quick ? "quick" : "catalog"), draft.copy?.profile_id, draft.preset?.names[0]]);
  const target = { workspace, scope, kind: "profile" as const, id: sourceID };
  let revision = item?.ref.revision ?? "absent";
  let base = item?.profile;
  let edit = templateEdit<Raw>(target, ack, revision, draftId);
  const stored = edit.read();
  const input = stored && ("profile" in stored.raw ? stored.raw : base && {
    profile: { ...base, display_name: stored.raw.rename }, customId: true,
  });
  const editor = createProfileEditor(scope, base, draft, action === "restore", { ack, current: available },
    { workspace, objectId: JSON.stringify([scope, sourceID, draftId]), input, change });
  const texts = Array.from(editor.fields.querySelectorAll("textarea"), field => {
    const copy = element("pre", "", "profile-prompt");
    copy.tabIndex = 0;
    copy.hidden = true;
    field.after(copy);
    return { field, copy };
  });
  let id = sourceID || input?.profile.profile_id || "";
  if (action === "create" && id) edit.setResource(resourceKey({ ...target, id }));
  let writing = false;
  let checking = false;
  let confirmed: ProfileV1 | undefined;
  let shadow = "";
  let review = !!stored && (stored.base !== revision || stored.reason === completedConflict);
  let latest: ProfileGetResult | undefined;
  let saved: { profile_id: string; summary: string } | undefined;
  body.append(identity, warning, status, roleCheck, comparison, models, editor.fields);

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
  editor.fields.addEventListener("focusout", () => edit.flush());

  function render() {
    if (!dialog.open || closed) return;
    const pending = edit.read();
    const locked = !available();
    const unknown = !!pending?.receipt && !writing;
    heading.textContent = [action === "save" ? t("编辑", "Edit") : labels[action], kindNames[draft.kind], layers[scope]].join(" · ");
    identity.hidden = !confirmed && !review && !unknown && !locked && action === "save";
    identity.replaceChildren(element("dt", t("工作区", "Workspace")), element("dd", workspace || t("未打开项目", "No project open")),
      element("dt", t("物理层", "Storage scope")), element("dd", layers[scope]));
    if (id) identity.append(element("dt", t("模板 ID", "Template ID")), element("dd", id),
      element("dt", t("基准版本", "Base version")), element("dd", pending?.base ?? revision));
    warning.hidden = action === "save" && !confirmed;
    warning.textContent = [impact(action, item?.profile.state === "archived"), confirmed && shadow].filter(Boolean).join("\n");
    const profile = confirmed ?? (action !== "save" ? editor.raw(base).profile : undefined);
    models.hidden = !profile;
    if (profile) {
      const bindings = profile.binding.slot ? t("自动分配", "Automatic")
        : profileModelLabels(profile, ack.capabilities.includes("profiles")).join("\n");
      const active = profile.state === "active";
      const permissions = profile.permission_ceiling;
      const original = options.draft.preset?.permissions ?? options.draft.copy?.permission_ceiling ?? base?.permission_ceiling ?? [];
      const removed = original.filter(key => !permissions.includes(key));
      const readonly = profile.mode === "plan" || profile.role === "explore" || !permissions.some(key => key !== "task");
      const risks = [
        profile.kind === "star" && t("为下级预选的写入和 Shell 也授权恒星自身。", "Write and Shell permissions for descendants also apply to this star."),
        t("Shell 可改写文件。实际权限受祖先、项目覆盖和后端限制，缺项不会自动补齐。", "Shell can modify files. Ancestors, project overrides and drivers can narrow permissions. No permissions are added automatically."),
        readonly && t("只读限制生效，不能写文件、使用 Shell 或 MCP。", "Read-only restrictions block file writes, Shell and MCP."),
        removed.length && t("以下权限已取消，相关操作受限 · ", "Operations limited by removed permissions · ") + limits(removed),
        profile.kind === "star" && !permissions.includes("task") && t("没有派发权限，不能发起子任务。", "Without delegation permission, this star cannot start subtasks."),
        profile.worktree === "isolated" && t("独立检出禁用 Shell 和 MCP。", "Isolated worktrees disable Shell and MCP."),
        scope === "project" && t("项目角色不能用于普通自动派发。", "Project roles are excluded from automatic dispatch in ordinary chats."),
      ];
      models.textContent = [
        [kindNames[profile.kind], profile.display_name, profile.role, active ? t("启用", "Enabled") : t("停用 · 归档", "Disabled · Archived")].join(" · "),
        profile.mode + " · " + t("权限上限 ", "Permission limits · ") + limits(permissions),
        bindings,
        profile.binding.slot && automaticHint(profile.kind),
        active && risks.filter(Boolean).join(" "),
        t("预检不发送选模请求，保存不会启动任务。", "Preflight sends no selection request. Saving does not start a task."),
      ].filter(Boolean).join("\n");
      if (profile.binding.slot && base && !base.binding.slot) {
        warning.textContent += t(" 改为自动分配会移除原有指定模型、备用项和强度。",
          " Automatic assignment removes the explicit model, fallbacks and effort settings.");
      }
    }
    if (scope === "project" && (action === "create" || action === "save" || action === "restore")) {
      warning.textContent += t(" 项目模板可随 Git 分享，勿写入凭据或本机配置。",
        " Project templates can be shared via Git. Omit credentials and local settings.");
    }
    status.textContent = [locked ? interrupted : "", review && !unknown && pending?.reason !== completedConflict ? conflict : "",
      unknown ? [unknownWrite, pending?.receipt?.request_id].join(" · ") :
        writing ? t("正在写入…", "Writing…") : pending?.reason || edit.problem() || saved?.summary,
      pending?.missing && (ack.mode === "ephemeral" ? t("仅本窗保留", "Kept in this window") : privateDraft)].filter(Boolean).join(" ");
    status.hidden = !status.textContent;
    editor.fields.disabled = locked || review || unknown || writing && action !== "save";
    if (editor.fields.disabled) editor.closeDirectory();
    for (const { field, copy } of texts) {
      field.hidden = editor.fields.disabled;
      copy.hidden = !field.hidden;
      copy.textContent = copy.hidden ? "" : field.value || t("（空）", "(Empty)");
    }
    buttons.replaceChildren();
    button(t("返回目录", "Back to catalog"), finish);
    if (unknown) {
      button(t("核实原回执", "Check original receipt"), verifyReceipt).disabled = checking || !canCheck() || !session.allows("get_command_receipt");
      return;
    }
    if (pending && !writing) button(t("放弃草稿", "Discard draft"), () => {
      if (edit.discard()) finish();
      else render();
    }, "danger-outline");
    if (writing || locked) return;
    if (review) {
      button(t("重读原目标", "Reload original target"), compare).disabled = checking || !canCheck();
      if (latest && action === "save" && latest.profile.state === editor.raw(base).profile.state) {
        button(t("保留草稿，改用此版本编辑", "Keep draft and edit this version"), retain);
      }
      if (action === "create") button(t("保留草稿，另选 ID", "Keep draft and choose another ID"), () => {
        review = false;
        comparison.replaceChildren();
        render();
        editor.focus();
      });
    } else if (action !== "save" || confirmed) {
      if (confirmed) button(t("调整权限", "Adjust permissions"), editor.adjust);
      button(confirmed ? t("确认生效", "Confirm changes") : action === "restore" ? t("确认恢复", "Reactivate")
        : profile?.state === "active" ? t("创建并启用", "Create and enable") : t("创建", "Create"),
      () => schedule(false, false, true), "primary");
    }
  }

  function finish() {
    if (closed) return;
    edit.flush();
    const focus = dialog.open && available();
    closed = true;
    ++epoch;
    editor.close();
    dialog.close();
    dialog.remove();
    options.finish(review || !!saved, focus, edit.read() ? undefined : saved);
  }
  dialog.oncancel = event => {
    event.preventDefault();
    finish();
  };

  function change(text: boolean, composing: boolean) {
    confirmed = undefined;
    schedule(text, composing);
  }

  function schedule(text: boolean, composing: boolean, explicit = false) {
    if (!available() || review || writing && action !== "save" || edit.read()?.receipt && !writing) return;
    const raw = editor.raw(base);
    const { profile } = raw;
    id = profile.profile_id;
    if (action === "create") edit.setResource(resourceKey({ ...target, id }));
    const { safe, missing } = safeFields(raw);
    if (safe.profile.initial_prompt !== profile.initial_prompt) safe.omittedPrompt = true;
    if (action === "save" && !composing && !writing && !edit.read()?.receipt && JSON.stringify(profile) === JSON.stringify(base)) {
      edit.discard();
      return render();
    }
    const valid = !composing && editor.read(base, explicit);
    const reason = composing ? t("输入尚未完成。", "Composition in progress.") : !valid ? editor.problem() :
      options.pending(id) || edit.blocked() && !writing ? unknownWrite :
      ((usesProfileCandidates(profile) || base && usesProfileCandidates(base)) && !ack.capabilities.includes("profiles")
         || profileUsesAntigravity(profile) && ack.mode !== "persistent")
        ? t("无法写入当前模型绑定，请核对权限。", "Check access to the selected model binding.")
        : !explicit && action !== "save" ? t("草稿尚未生效。", "Draft not applied.") : "";
    const evidence = editor.evidence();
    const reviewed = explicit && !!confirmed;
    const authorized = explicit && (action !== "save" || reviewed);
    const token = epoch;
    const sessionGeneration = session.generation;
    const generation = editor.generation();
    edit.change(raw, safe, { missing, reason, immediate: !text,
      ...(!reason && valid && { run: async (ctx: EditContext) => {
        const key = { ...target, id: profile.profile_id };
        const connection = () => session.connection.status === "connected" && session.connection.negotiated === ack
          && ack.instance_id === instance && session.allows("profile_get");
        const current = () => ctx.current() && connection() && supportsMethod(ack, "profile_save")
          && !options.pending(key.id) && session.workspace === workspace && session.generation === sessionGeneration && ctx.base === revision
          && (authorized ? available() && token === epoch && generation === editor.generation() : closed || available());
        writing = true;
        render();
        let ticket: GetCommandReceiptParams | undefined;
        try {
          if (!current()) return ctx.fail(interrupted);
          if (draft.copy && workspace) {
            const taken = await profile_get({ params: { workspace, profile_id: key.id } }).then(() => true,
              (error: BridgeError) => error.code !== "not_found");
            if (taken) return ctx.fail(t("该 ID 已被占用或无法核实，请为副本换一个 ID。", "Choose another ID. This ID is in use or could not be verified."));
          }
          const problem = await verifyProfile(profile, { ack, current }, evidence)
            .catch(() => t("无法核实本机配置或模型目录。", "Could not verify the configuration or model catalog."));
          if (!current()) return ctx.fail(interrupted);
          if (problem) return ctx.fail(problem);
          if (action !== "restore") {
            const currentShadow = profile.state === "active" ? await overrides(key) : "";
            if (!current()) return ctx.fail(interrupted);
            if (reviewed ? currentShadow !== shadow : currentShadow || base && expands(base, profile)) {
              confirmed = profile;
              shadow = currentShadow;
              return ctx.fail(reviewed ? t("下层版本已变化，请重新核对后确认。", "Lower-scope revisions changed. Review again.")
                : shadow ? t("可能遮蔽下层同名角色，请核对后确认。", "This may override a lower-scope role. Review to confirm.")
                : t("角色权限扩大，请核对后确认。", "Role permissions increased. Review to confirm."));
            }
          }
          const layer = !workspace && scope === "global" ? { scope } as const : { workspace, scope };
          const receipt = await profile_save({ ack, current, remember(params) { ctx.remember(params); ticket = params; },
            params: { ...layer, profile_id: key.id, expected_revision: ctx.base, profile } });
          if (!connection()) return ctx.unknown(unknownWrite);
          const file = await readBack(key, receipt);
          if (!connection()) return ctx.unknown(unknownWrite);
          if (file === "conflict") return changedAfterWrite(ctx);
          if (file === "absent" || !("profile" in file)) return ctx.unknown(unknownWrite);
          complete(ctx, file);
        } catch (error) {
          const failure = error as BridgeError;
          if (!refused(ticket, failure)) return ctx.unknown(unknownWrite);
          const clash = failure.code === "profile_conflict";
          if (clash && action !== "create" && !closed) review = true;
          ctx.fail(clash ? action === "create" ? t("此 ID 已存在，请换用其他 ID。", "ID in use. Choose another ID.") : conflict
            : failure.code === "write_not_submitted" ? interrupted : problem(error));
        } finally {
          writing = false;
          render();
        }
      } }),
    });
    render();
  }

  function changedAfterWrite(ctx: EditContext) {
    pauseConflict(ctx, edit);
    latest = confirmed = undefined;
    review = true;
  }

  function complete(ctx: EditContext, file: ProfileGetResult) {
    ctx.applied(file.revision);
    revision = file.revision;
    base = file.profile;
    if (closed) {
      if (!edit.read() && options.sameDirectory()) {
        options.onWritten({ scope, revision, profile_id: base.profile_id, state: base.state });
      }
      return;
    }
    confirmed = undefined;
    review = false;
    const { profile_id, state } = base;
    options.onWritten({ scope, revision, profile_id, state });
    saved = { profile_id, summary: [layers[scope], profile_id, applied].join(" · ") };
    if (action !== "save" && available() && !edit.read()) finish();
  }

  function canCheck() {
    return ownsResource(workspace, scope, session.workspace) && session.allows("profile_get");
  }

  function verifyReceipt() {
    const pending = edit.read();
    const ticket = pending?.receipt;
    if (!ticket || checking || !canCheck() || !session.allows("get_command_receipt")) return;
    const { connection: owner, generation } = session;
    const current = () => owner === session.connection && generation === session.generation && canCheck() && session.allows("get_command_receipt");
    const key = { ...target, id };
    edit.verify(async ctx => {
      checking = true;
      render();
      try {
        if (!current() || ctx.base !== pending.base || ctx.generation !== pending.generation) return ctx.unknown(unknownWrite);
        const result = await originalReceipt(ticket, key, "rename" in pending.raw ? "active" : pending.raw.profile.state);
        if (!current() || !result) return ctx.unknown(unknownWrite);
        if (result.error) return ctx.fail(t("原写入已被拒绝。", "Original write rejected.") + " · " + result.error);
        const file = await readBack(key, result.receipt!);
        if (!current()) return ctx.unknown(unknownWrite);
        if (file === "conflict") return changedAfterWrite(ctx);
        if (file === "absent" || !("profile" in file)) return ctx.unknown(unknownWrite);
        complete(ctx, file);
      } catch {
        ctx.unknown(unknownWrite);
      } finally {
        checking = false;
        render();
      }
    });
  }

  async function compare() {
    if (!review || checking || !canCheck()) return;
    const token = ++epoch;
    const owner = session.connection;
    const current = () => token === epoch && !closed && owner === session.connection && canCheck();
    checking = true;
    latest = undefined;
    comparison.replaceChildren();
    render();
    try {
      const layer = !workspace && scope === "global" ? { scope } as const : { workspace, scope };
      const result = await profile_get({ params: { ...layer, profile_id: id } });
      if (!current()) return;
      if (result.scope !== scope || result.profile.profile_id !== id || !/^[0-9a-f]{64}$/.test(result.revision)) throw { code: "invalid_result" };
      latest = result;
      comparison.append(element("h3", t("当前文件", "Current file")),
        describe({ ref: { scope, profile_id: id, revision: result.revision }, profile: result.profile }),
        element("h3", t("保留的草稿", "Retained draft")));
      if (action !== "create" && (result.profile.state !== editor.raw(base).profile.state || action === "restore")) comparison.append(element("p",
        t("状态已变化，请返回目录重新选择。", "Status changed. Select the role again.")));
    } catch (error) {
      if (current()) comparison.append(element("p", problem(error), "profile-error"));
    } finally {
      checking = false;
      render();
    }
  }

  function retain() {
    if (!latest || !available() || !review || !edit.discard()) return;
    base = latest.profile;
    revision = latest.revision;
    edit = templateEdit<Raw>(target, ack, revision);
    latest = confirmed = undefined;
    review = false;
    comparison.replaceChildren();
    const raw = editor.raw(base);
    const { safe, missing } = safeFields(raw);
    if (safe.profile.initial_prompt !== raw.profile.initial_prompt) safe.omittedPrompt = true;
    edit.change(raw, safe, { missing, reason: t("已保留草稿。继续编辑后将整份替换核对的版本。", "Draft kept. The next edit will replace the reviewed version.") });
    render();
    editor.focus();
  }

  function update() {
    ++epoch;
    confirmed = undefined;
    if (!available()) return finish();
    render();
    const registration = draft.roleRegistration;
    if (registration && canManageRoles(ack)) {
      roleCheck.hidden = false;
      showRoleCheck(roleCheck, registration, available);
    }
  }
  function resume() {
    if (closed || dialog.open || panel.hidden) return;
    if (draft.quick) dialog.showModal();
    else dialog.show();
    render();
    if (action === "restore") editor.adjust();
    else editor.focus();
  }
  resume();
  function leave(next: () => void) {
    finish();
    next();
  }
  return { resume, update, leave };
}
