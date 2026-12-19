import { supportsMethod } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { profile_archive, profile_delete, profile_get, profile_save, type WriteGuard } from "./bridge";
import { verifyProfile } from "./profile-bindings";
import { createProfileEditor, type ProfileDraft } from "./profile-editor";
import { automaticHint } from "./profile-models";
import { kindNames, limits } from "./profile-presets";
import { profileModelLabels, profileUsesAntigravity, usesProfileCandidates } from "./profile-types";
import type { ProfileDetail } from "./profiles";
import { canManageRoles, showRoleCheck } from "./role-choice";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type {
  BridgeError, ProfileArchiveParams, ProfileGetResult, ProfileScope, ProfileV1, ProfileWriteReceipt,
} from "./types";
import "./profile-management.css";

const labels = { create: t("新建", "Create"), save: t("保存", "Save"), archive: t("停用并归档", "Disable and archive"), restore: t("恢复启用", "Reactivate"), delete: t("永久删除", "Delete permanently") };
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
  onWritten: (receipt: ProfileWriteReceipt) => void;
  describe: (item: ProfileDetail) => HTMLElement;
  problem: (error: unknown) => string;
  suspend: (text: string, focus: boolean) => void;
  finish: (reload: boolean, focus: boolean, result?: { profile_id: string; summary: string }) => void;
}

// A failure without a matching, definite rejection must not unlock another write.
const rejected = new Set([
  "invalid_workspace", "not_found", "storage_error", "core_closing", "profile_invalid", "profile_unsafe",
  "profile_io_error", "binding_mismatch", "permission_escalation", "rules_error", "protocol_error",
  "unsupported_command", "instance_changed", "request_id_conflict", "idempotency_full", "command_failed",
]);

function target(workspace: string, scope: ProfileScope, profile_id: string, expected_revision: string): ProfileArchiveParams {
  if (!workspace && scope === "global") return { scope, profile_id, expected_revision };
  return { workspace, scope, profile_id, expected_revision };
}

function sameAccessAndModels(a: ProfileV1, b: ProfileV1) {
  const access = (p: ProfileV1) => [
    p.kind, p.role, p.state, p.mode, p.worktree, [...p.permission_ceiling].sort(),
    [...p.input_modalities].sort(), [...p.output_modalities].sort(),
    [p.binding, ...p.fallbacks ?? []].map(m => [m.slot, m.driver, m.model, m.effort]),
  ];
  return JSON.stringify(access(a)) === JSON.stringify(access(b));
}

function impact(action: ProfileAction, scope: ProfileScope, archived: boolean) {
  const lower = scope === "global" ? "" : t("下层同 ID 的活动模板可能重新生效，需重新选择。",
    " An active template with the same ID in a lower scope may take effect again. Select it again to use it.");
  switch (action) {
    case "delete": return t("永久删除此层的模板文件，无法撤销。",
      "This permanently deletes the template file in this scope. You cannot undo this action.") + lower;
    case "archive": return t("仅撤下此层模板，保留文件，可稍后恢复。",
      "This removes the template from use in this scope. The file remains available for restore.") + lower;
    case "restore": return t("将此归档版本恢复为启用状态，可能遮蔽下层同 ID 的模板。",
      "This reactivates the archived version and may override a template with the same ID in a lower scope.");
    case "save": return archived ? t("保存后仍为归档状态。需要启用时请单独恢复。",
      "Saving keeps this template archived. Restore it separately to activate it.") : t("将替换此层模板的全部字段。", "This replaces all fields of the template in this scope.");
    case "create": return t("仅在此层没有同 ID 文件时新建，已有模板不会被覆盖。",
      "Creates a template only if this scope has no file with the same ID. Existing templates are preserved.");
  }
}

// One owner survives dismissal while awaiting a receipt or verifying an
// unknown outcome. A later ACK may authorize a fresh read, never the old write.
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
  const editor = action === "create" || action === "save" || action === "restore"
    ? createProfileEditor(scope, item?.profile, options.draft, action === "restore", { ack, current: available }) : undefined;
  // Disabled textareas cannot be traversed or scrolled with the keyboard.
  // Keep the controls intact and expose their full text during comparison.
  const texts = Array.from(editor?.fields.querySelectorAll("textarea") ?? [], field => {
    const copy = element("pre", "", "profile-prompt");
    copy.tabIndex = 0;
    copy.hidden = true;
    field.after(copy);
    return { field, copy };
  });
  const generation = () => editor?.generation() ?? 0;
  let revision = item?.ref.revision ?? "absent";
  let base = item?.profile;
  let id = item?.ref.profile_id ?? "";
  let confirmed: { version: number; profile: ProfileV1 | undefined } | undefined;
  let writing = false;
  let checking = false;
  let review: "conflict" | "unknown" | undefined;
  let latest: ProfileGetResult | "absent" | undefined;
  let saved: { profile_id: string; summary: string } | undefined;
  let discard = false;
  let message = "";

  body.append(identity, warning, status, roleCheck, comparison, models);
  if (editor) body.append(editor.fields);
  else body.append(element("p", item!.profile.display_name, "profile-name"), describe(item!));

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

  function render() {
    const name = action === "create" && confirmed?.profile?.state === "active" ? t("新建并启用", "Create and enable") : labels[action];
    const locked = !available();
    const pending = writing || review === "unknown" && !latest;
    heading.textContent = discard ? t("放弃未保存的模板草稿？", "Discard the unsaved template?") : review ? t("核对模板版本", "Check template version")
      : saved ? t("模板操作已完成", "Template update complete") : confirmed ? (locale === "zh-CN" ? `确认${name}模板？` : `Confirm template action · ${name}`) : (locale === "zh-CN"
        ? `${action === "save" ? "编辑" : name}${kindNames[options.draft.kind]} · ${layers[scope]}`
        : `${action === "save" ? "Edit" : name} ${kindNames[options.draft.kind]} · ${layers[scope]}`);
    identity.hidden = !!editor && !confirmed && !review && !locked;
    identity.replaceChildren(element("dt", t("工作区", "Workspace")), element("dd", workspace || t("未打开项目", "No project open")),
      element("dt", t("物理层", "Storage scope")), element("dd", layers[scope]));
    if (id) identity.append(element("dt", t("模板 ID", "Template ID")), element("dd", id),
      element("dt", t("基准版本", "Base version")), element("dd", revision));
    warning.hidden = !confirmed || !!review || !!saved;
    warning.textContent = impact(action, scope, item?.profile.state === "archived");
    const profile = confirmed?.profile;
    models.hidden = !editor || !profile || !!saved;
    if (editor && profile) {
      const bindings = profile.binding.slot ? t("自动分配", "Automatic")
        : profileModelLabels(profile, ack.capabilities.includes("profiles")).join("\n");
      const active = profile.state === "active";
      const permissions = profile.permission_ceiling;
      const original = options.draft.preset?.permissions ?? item?.profile.permission_ceiling ?? [];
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
      if (profile.binding.slot && item && !item.profile.binding.slot) {
        warning.textContent += t(" 改为自动分配会移除原有指定模型、备用项和强度。",
          " Automatic assignment removes the explicit model, fallbacks and effort settings.");
      }
    }
    if (scope === "project" && (action === "create" || action === "save" || action === "restore")) {
      warning.textContent += t(" 项目模板可随 Git 分享，勿写入凭据或本机配置。",
        " Project templates can be shared via Git. Omit credentials and local settings.");
    }
    status.textContent = writing ? (locale === "zh-CN" ? `正在等待${name}回执…` : `Waiting for confirmation · ${name}…`) : [message,
      locked && !saved ? t("原连接或目录已变化。此处保留原目标，不能再提交，请返回目录重新打开。",
        "The connection or directory changed. You can still view the original target here. Reopen it from the catalog before submitting.") : "",
      review && !canCheck() ? t("请在原工作区连接支持读取模板的 Core 后核实。",
        "Return to the original workspace and connect to a Core that can read templates to verify the result.") : "",
    ].filter(Boolean).join(" ");
    status.hidden = !status.textContent;
    if (editor) {
      editor.fields.disabled = writing || !!confirmed || !!review || discard || !!saved || locked;
      if (editor.fields.disabled) editor.closeDirectory();
      for (const { field, copy } of texts) {
        field.hidden = editor.fields.disabled;
        copy.hidden = !field.hidden;
        copy.textContent = copy.hidden ? "" : field.value || t("（空）", "(Empty)");
      }
    }
    buttons.replaceChildren();
    if (discard) {
      button(t("保留草稿", "Keep draft"), cancelDiscard);
      if (editor && !locked && !review && !saved) {
        button(t("保存并继续", "Save and continue"), () => {
          cancelDiscard();
          prepare();
        }, "primary");
      }
      button(t("放弃草稿并返回", "Discard draft and go back"), finish, "danger");
      return;
    }
    if (pending) button(t("暂时收起", "Hide for now"), suspend);
    else button(review === "unknown" ? t("已核实，返回目录", "Verified · Back to catalog") : confirmed && editor && !review && !saved && !locked
      ? t("继续编辑", "Continue editing") : t("返回目录", "Back to catalog"), back);
    if (writing || saved) return;
    if (review) {
      const check = button(checking ? t("正在重读…", "Reloading…") : t("重读原目标", "Reload original target"), verify);
      check.disabled = checking || !canCheck();
      if (review === "conflict" && latest && editor && !locked && (action === "create"
        || action === "save" && latest !== "absent" && latest.profile.state === item!.profile.state)) {
        button(action === "create" ? t("保留草稿，修改 ID", "Keep draft and change ID") : t("保留草稿，改用此版本编辑", "Keep draft and edit this version"), retain);
      }
    } else if (!locked) {
      if (!confirmed) button(action === "save" ? name : `${name}…`, prepare, "primary");
      else {
        if (editor && profile?.state === "active") button(t("调整权限", "Adjust permissions"), () => {
          back();
          editor.adjust();
        });
        button((locale === "zh-CN" ? `确认${name}` : `Confirm · ${name}`), submit, action === "delete" ? "danger" : action === "save" ? "warning" : "primary");
      }
    }
  }

  function focusStart() {
    body.scrollTop = 0;
    buttons.querySelector("button")!.focus({ preventScroll: true });
  }

  function finish() {
    const focus = dialog.open;
    closed = true;
    epoch++;
    editor?.close();
    dialog.close();
    dialog.remove();
    options.finish(!!review || !!saved, focus, saved);
  }

  function suspend() {
    epoch++;
    checking = false;
    dialog.close();
    notify(true);
  }

  function notify(focus: boolean) {
    const owner = `${workspace || t("未打开项目", "No project open")} · ${layers[scope]} · ${id}`;
    options.suspend(`${owner}　${writing ? t("正在等待模板操作回执…", "Waiting for the template update…") : message}`, focus);
  }

  function cancelDiscard() {
    discard = false;
    render();
    if (editor && !editor.fields.disabled) editor.focus();
    else focusStart();
  }

  function back() {
    if (discard) return cancelDiscard();
    if (writing || review === "unknown" && !latest) return suspend();
    if (confirmed && editor && !review && !saved && available()) {
      confirmed = undefined;
      id = item?.ref.profile_id ?? "";
      return cancelDiscard();
    }
    if (editor?.dirty() && (!saved || confirmed?.version !== generation())) {
      discard = true;
      render();
      focusStart();
      return;
    }
    finish();
  }
  dialog.oncancel = event => {
    event.preventDefault();
    if (review === "unknown" && !discard) suspend();
    else back();
  };

  function prepare() {
    if (!available() || writing || review || saved || discard) return;
    const profile = editor?.read(base);
    if (editor && !profile) return;
    if (profile && ((usesProfileCandidates(profile) || item && usesProfileCandidates(item.profile)) && !ack.capabilities.includes("profiles")
      || profileUsesAntigravity(profile) && !(ack?.mode === "persistent"))) {
      message = t("本次连接缺少写入此模板模型绑定的权限。请重新连接支持相应能力的 Core。",
        "This connection cannot write the template’s model binding. Connect to a Core that supports it.");
      render();
      status.focus();
      return;
    }
    id = item?.ref.profile_id ?? profile!.profile_id;
    confirmed = { version: generation(), profile };
    message = "";
    if (action === "save" && profile && item && item.ref.scope === scope && item.ref.revision === revision
      && sameAccessAndModels(item.profile, profile)) return void submit(true);
    render();
    focusStart();
  }

  async function submit(direct = false) {
    if (!confirmed || writing || discard || review || saved || !available()) return;
    const draft = confirmed;
    const token = epoch;
    const params = target(workspace, scope, id, revision);
    const current = () => available() && epoch === token && confirmed === draft && generation() === draft.version
      && id === params.profile_id && revision === params.expected_revision && writing;
    writing = true;
    render();
    status.focus();
    const unavailableModel = new Error();
    try {
      if (direct && scope !== "global" && draft.profile?.state === "active") {
        const lower: ProfileScope[] = scope === "project" ? ["workspace", "global"] : ["global"];
        const overrides = await Promise.all(lower.map(layer =>
          profile_get({ params: { workspace, scope: layer, profile_id: id } })
            .then(file => file.scope !== layer || file.profile.profile_id !== id || file.profile.state === "active",
              (error: BridgeError) => error.code !== "not_found")));
        if (!current()) throw { code: "write_not_submitted" };
        if (overrides.some(Boolean)) {
          writing = false;
          message = t("此角色可能遮蔽下层同名模板，请核对后保存。", "This role may override a lower-scope template with the same ID. Review before saving.");
          render();
          focusStart();
          return;
        }
      }
      if (editor && draft.profile) {
        const problem = await verifyProfile(draft.profile, { ack, current }, editor.evidence())
          .catch(() => t("无法读取本机配置或模型目录。", "Could not read the local configuration or model catalog."));
        if (!current()) throw { code: "write_not_submitted" };
        if (problem) {
          unavailableModel.message = problem;
          throw unavailableModel;
        }
      }
      const receipt = action === "archive" ? await profile_archive({ params, ack, current })
        : action === "delete" ? await profile_delete({ params, ack, current })
        : await profile_save({ params: { ...params, profile: draft.profile! }, ack, current });
      if (!matches(receipt, draft.profile)) throw { code: "run_unresolved" };
      options.onWritten(receipt);
      const summary = (locale === "zh-CN"
        ? `${layers[scope]}模板 ${id} 已${labels[action]}。`
        : `${layers[scope]} template ${id} · Action completed · ${labels[action]}.`)
        + (action === "create" ? receipt.state === "active" ? t(" 已启用。", " Enabled.") : t(" 已归档。", " Archived.") : "");
      saved = { profile_id: id, summary };
      // Only a verified receipt can outlive the original detail selection.
      if (options.sameDirectory() && draft.version === generation()) return finish();
      message = summary + t(" 此回执仅对应原目标。", " This confirmation applies only to the original target.");
    } catch (error) {
      const failure = error as BridgeError | null;
      const code = failure?.code;
      const request = failure?.request_id;
      const suffix = typeof request === "string" && /^[0-9a-f]{32}$/.test(request) ? (locale === "zh-CN" ? ` 请求 ID ${request}` : ` Request ID ${request}`) : "";
      if (error === unavailableModel) message = t("模板未提交。", "Template not submitted. ") + unavailableModel.message;
      else if (code === "write_not_submitted") message = t("本次操作未提交，请核对目标后重新确认。", "Nothing was submitted. Check the target and confirm again.");
      else if (code === "profile_conflict") {
        review = "conflict";
        message = t("模板版本冲突，未覆盖文件。请重读此层并对照原稿。",
          "Template version conflict. The file was left intact. Reload this scope and compare it with your draft.") + suffix;
      } else if (code && rejected.has(code)) {
        message = t("Core 已拒绝本次操作。", "Core rejected this request. ") + problem(error);
      } else {
        review = "unknown";
        message = (locale === "zh-CN"
          ? `${labels[action]}结果未知，请核实原目标，切勿重复提交。${suffix}`
          : `${labels[action]} · Outcome unknown. Check the original target before taking further action. Do not resubmit.${suffix}`);
      }
      if (editor && !review) confirmed = undefined;
    }
    writing = false;
    if (!dialog.open) return notify(false);
    const hadButtonFocus = buttons.contains(document.activeElement);
    render();
    if (epoch === token || hadButtonFocus) status.focus();
  }

  // Rust also checks the canonical save digest and request ID before delivery.
  function matches(receipt: ProfileWriteReceipt, profile: ProfileV1 | undefined) {
    if (receipt?.scope !== scope || receipt.profile_id !== id) return false;
    return action === "delete" ? receipt.revision === "absent" && receipt.state === undefined
      : /^[0-9a-f]{64}$/.test(receipt.revision) && receipt.state === (action === "archive" ? "archived" : profile!.state);
  }

  function canCheck() {
    return (!workspace || session.workspace === workspace) && session.allows("profile_get");
  }

  async function verify() {
    if (!review || checking || !canCheck()) return;
    const token = ++epoch;
    const owner = session.connection;
    const current = () => token === epoch && dialog.open && owner === session.connection && canCheck();
    checking = true;
    latest = undefined;
    comparison.replaceChildren();
    render();
    status.focus();
    try {
      const params = !workspace && scope === "global" ? { scope, profile_id: id } as const : { workspace, scope, profile_id: id };
      const result = await profile_get({ params });
      if (!current()) return;
      if (result.scope !== scope || result.profile.profile_id !== id || !/^[0-9a-f]{64}$/.test(result.revision)) {
        throw { code: "invalid_result" };
      }
      const { profile, revision } = result;
      const state = profile.state === "archived" ? t("已归档", "Archived") : t("已启用", "Active");
      comparison.append(element("h3", (locale === "zh-CN" ? `当前文件 · ${state}` : `Current file · ${state}`)), element("p", profile.display_name, "profile-name"),
        describe({ ref: { scope, profile_id: id, revision }, profile }));
      latest = result;
      if (review === "conflict" && action === "restore") {
        comparison.append(element("p", t("归档版本已变化，请返回目录核对最新内容后再恢复。",
          "The archived version changed. Reopen the latest role from the catalog before restoring.")));
      } else if (review === "conflict" && action === "save" && profile.state !== item!.profile.state) {
        comparison.append(element("p", t("启用状态已变化，请返回目录重新选择。",
          "The activation status changed. Go back to the catalog and select the template again.")));
      }
    } catch (error) {
      if (!current()) return;
      if ((error as BridgeError)?.code === "not_found") {
        latest = "absent";
        comparison.append(element("p", t("此层当前没有同 ID 的模板。", "This scope has no template with that ID.")));
      } else comparison.append(element("p", t("未能核实。", "Unable to verify. ") + problem(error), "profile-error"));
    }
    checking = false;
    comparison.append(element("h3", editor ? t("保留的草稿", "Retained draft") : t("原版本", "Original version")));
    render();
    focusStart();
  }

  function retain() {
    if (!available() || !latest || review !== "conflict") return;
    if (action === "save" && latest !== "absent") {
      revision = latest.revision;
      base = latest.profile;
    }
    id = item?.ref.profile_id ?? "";
    latest = confirmed = review = undefined;
    comparison.replaceChildren();
    message = action === "create" ? t("仍按新建保存，请使用未占用的 ID。", "You are still creating a template. Use an available ID.")
      : t("已保留全部草稿字段。再次保存将整份替换刚才核对的版本。",
        "All draft fields were kept. Saving again replaces the entire version you just reviewed.");
    render();
    editor!.focus();
  }

  // Only this read outside the disabled fieldset can use a new connection.
  function refreshRoleCheck() {
    roleCheck.replaceChildren();
    const registration = options.draft.roleRegistration;
    roleCheck.hidden = !registration || available();
    if (!registration || roleCheck.hidden) return;
    const owner = session.connection;
    showRoleCheck(roleCheck, registration, () => !closed && dialog.open && !panel.hidden && owner === session.connection
      && workspace === session.workspace && owner.status === "connected" && canManageRoles(owner.negotiated));
  }

  function update() {
    epoch++;
    checking = false;
    latest = undefined;
    comparison.replaceChildren();
    discard = false;
    if (dialog.open) {
      const focus = buttons.contains(document.activeElement) || editor?.fields.contains(document.activeElement);
      render();
      refreshRoleCheck();
      if (focus) focusStart();
    }
  }

  function openDialog() {
    if (action === "delete" || options.draft.quick) dialog.showModal();
    else dialog.show();
  }

  function resume() {
    if (closed || dialog.open || panel.hidden) return;
    openDialog();
    render();
    refreshRoleCheck();
    focusStart();
  }

  resume();
  if (editor && action === "restore") editor.adjust();
  else if (editor) editor.focus();
  else prepare();
  return { resume, update };
}
