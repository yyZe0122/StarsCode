import { profile_archive, profile_delete, profile_get, profile_save, workflow_archive, workflow_delete,
  workflow_get, workflow_save } from "./bridge";
import { t } from "./i18n";
import { validBusinessId } from "./business-id";
import { openEdit, retainedTargets, unresolvedEdit, type EditContext } from "./edit-queue";
import { completedConflict } from "./edit-receipt";
import { applied, conflict, dispatchEdit, interrupted, originalReceipt, pauseConflict, pendingTemplate, readBack, refused,
  resourceKey, safeFields, templateEdit, unknownWrite, type TemplateTarget } from "./stars-edits";
import type { ThreadSession } from "./session";
import { iconButton } from "./star-icons";
import { element } from "./turn";
import type { BridgeError, GetCommandReceiptParams, Negotiated, ProfileSummary, ProfileV1, ProfileWriteReceipt, WorkflowSummary, WorkflowV1, WorkflowWriteReceipt } from "./types";
import type { createWorkflowStart } from "./workflow-start";
import { ownsResource } from "./workflow-workspace";

export type Resource = WorkflowSummary | ProfileSummary;
export const scopeLabels = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };
export const resourceId = (row: Resource) => "workflow_id" in row ? row.workflow_id : row.profile_id;
export type Change = "archive" | "restore" | "delete";
type Receipt = WorkflowWriteReceipt | ProfileWriteReceipt;

function physical(workspace: string, scope: Resource["scope"]) {
  return !workspace && scope === "global" ? { scope } as const : { workspace, scope };
}

async function read(workspace: string, row: Resource, id: string) {
  const target = physical(workspace, row.scope);
  const file = "workflow_id" in row
    ? await workflow_get({ params: { ...target, workflow_id: id } })
    : await profile_get({ params: { ...target, profile_id: id } });
  const key = "workflow" in file ? file.workflow.workflow_id : file.profile.profile_id;
  if (file.scope !== row.scope || key !== id || !/^[a-f0-9]{64}$/.test(file.revision)) throw { code: "invalid_result" };
  return file;
}

async function lowerVersion(workspace: string, row: Resource) {
  if (row.state !== "active" || row.scope === "global" || row.shadowed_by) return;
  const layers: Resource["scope"][] = row.scope === "project" ? ["workspace", "global"] : ["global"];
  for (const scope of layers) {
    const saved = await read(workspace, { ...row, scope }, resourceId(row)).catch((error: BridgeError) => {
      if (error.code !== "not_found") throw error;
    });
    if (saved && ("workflow" in saved ? saved.workflow : saved.profile).state === "active") return { scope, revision: saved.revision };
  }
}

function confirmation(row: Resource, remove: boolean, shadow?: { scope: Resource["scope"]; revision: string }) {
  const dialog = element("dialog", "", "stars-confirm");
  const cancel = element("button", t("取消", "Cancel"));
  cancel.autofocus = true;
  const ok = element("button", remove ? t("永久删除", "Delete permanently") : t("确认更改", "Confirm changes"), remove ? "danger" : "primary");
  const title = remove ? t("永久删除「" + row.display_name + "」？", "Permanently delete “" + row.display_name + "”?")
    : t("确认修改「" + row.display_name + "」？", "Confirm changes to “" + row.display_name + "”?");
  dialog.setAttribute("aria-label", title);
  dialog.append(element("h3", title), element("p", [scopeLabels[row.scope], resourceId(row), row.revision.slice(0, 12)].join(" · ")));
  if (remove) {
    dialog.append(element("p", t("此操作无法撤销。", "This cannot be undone.")));
    if ("workflow_id" in row) dialog.append(element("p", t("仅核查已发现的实例。已冻结的实例不受影响。",
      "Only known runs were checked. Frozen instances are unaffected.")));
    else dialog.append(element("p", t("引用此版本的星链需要重新绑定角色。", "Chains referencing this revision will need a new role binding.")));
  }
  if (shadow) {
    const lower = scopeLabels[shadow.scope] + " · " + shadow.revision.slice(0, 12);
    dialog.append(element("p", remove ? t("同 ID 的" + lower + "版本将重新生效。", "The " + lower + " version with this ID will take effect again.")
      : t("更改后将遮蔽同 ID 的" + lower + "版本。", "Changes will override the " + lower + " version with this ID."), "stars-warning"));
  }
  const bar = element("div", "", "line");
  bar.append(cancel, ok);
  dialog.append(bar);
  document.body.append(dialog);
  return new Promise<boolean>(resolve => {
    cancel.onclick = () => dialog.close();
    ok.onclick = event => { if (event.detail <= 1) dialog.close("confirmed"); };
    dialog.onclose = () => {
      dialog.remove();
      resolve(dialog.returnValue === "confirmed");
    };
    dialog.showModal();
    cancel.focus();
  });
}

// Commands own an immutable physical snapshot. A new selection can never
// redirect an operation or supply a new revision to a failed attempt.
export function createStarActions<T extends Resource>(session: ThreadSession, host: HTMLElement,
  direct: ReturnType<typeof createWorkflowStart>["direct"], allowed: () => boolean, blocked: (row: T) => boolean,
  switchTo: (next: () => void) => void,
  changed: (row: T, receipt?: Receipt) => void, kind: TemplateTarget["kind"], reload: () => void) {
  const bar = element("div", "", "stars-feedback line");
  const message = element("p");
  message.setAttribute("role", "status");
  const action = element("button", "", "quiet");
  const nextReceipt = element("button", t("下一项待核实", "Next receipt"), "quiet");
  const close = iconButton(element("button", "", "quiet icon"), "close", t("关闭", "Close"));
  bar.append(message, action, nextReceipt, close);
  bar.hidden = true;
  host.append(bar);
  let busy = false;
  let unknown = false;
  let owner = "";
  function show(text: string, label?: string, click?: () => void) {
    message.textContent = text;
    bar.hidden = !text;
    action.hidden = !click;
    action.disabled = false;
    action.textContent = label ?? "";
    action.onclick = click ?? null;
    nextReceipt.hidden = true;
    nextReceipt.onclick = null;
    close.hidden = unknown || busy;
    bar.classList.toggle("stars-warning", unknown);
  }
  close.onclick = () => show("");
  const targetOf = (row: Resource): TemplateTarget => ({
    workspace: session.workspace, id: resourceId(row), scope: row.scope, kind,
  });
  function locked(row: Resource) {
    const key = resourceKey(targetOf(row));
    return direct.locks.has(key) || pendingTemplate(targetOf(row));
  }
  function rename(row: T, written: (name: string, receipt: Receipt) => void) {
    const { workspace, connection, generation } = session;
    if (connection.status !== "connected") return;
    const ack = connection.negotiated;
    const key = targetOf(row);
    const { id, scope } = key;
    const edit = templateEdit<{ rename: string }>(key, ack, row.revision);
    const stored = edit.read();
    if (edit.pending() || stored && (!("rename" in stored.raw) || stored.receipt || stored.base !== row.revision)) return;
    const valid = () => session.workspace === workspace && connection === session.connection
      && session.generation === generation && session.allows(kind === "profile" ? "profile_save" : "workflow_save");
    function change(name: string, composing: boolean) {
      const raw = { rename: name };
      const { safe, missing } = safeFields(raw);
      const reason = composing ? t("输入尚未完成。", "Composition in progress.")
        : !/\P{White_Space}/u.test(name) ? t("请填写名称。", "Enter a name.") : "";
      if (!reason && name === row.display_name && !edit.read()?.receipt && edit.discard()) return show("");
      owner = workspace;
      edit.change(raw, safe, { reason, missing, ...(!reason && { run: async (ctx: EditContext) => {
        const current = () => valid() && ctx.current() && !direct.locks.has(resourceKey(key));
        let ticket: GetCommandReceiptParams | undefined;
        try {
          if (!current()) return ctx.fail(interrupted);
          const lower = await lowerVersion(workspace, row);
          if (!current()) return ctx.fail(interrupted);
          if (lower && (!allowed() || !await confirmation(row, false, lower) || !current()
              || JSON.stringify(await lowerVersion(workspace, row)) !== JSON.stringify(lower))) return ctx.fail(interrupted);
          const file = await read(workspace, row, id);
          if (file.revision !== ctx.base || ("workflow" in file ? file.workflow : file.profile).state !== row.state)
            return ctx.fail(conflict);
          if ("workflow" in file && direct.writePending(workspace, file)) return ctx.fail(unknownWrite);
          const write = { ack, current, remember(value: GetCommandReceiptParams) { ctx.remember(value); ticket = value; } };
          const params = { ...physical(workspace, scope), expected_revision: ctx.base };
          const receipt = "workflow" in file
            ? await workflow_save({ ...write, params: { ...params, workflow_id: id, workflow: { ...file.workflow, display_name: name } } })
            : await profile_save({ ...write, params: { ...params, profile_id: id, profile: { ...file.profile, display_name: name } } });
          if (!valid()) return ctx.unknown(unknownWrite);
          const result = await readBack(key, receipt);
          if (!valid()) return ctx.unknown(unknownWrite);
          if (result === "conflict") return pauseConflict(ctx, edit);
          ctx.applied(receipt.revision);
          row.display_name = name;
          row.revision = receipt.revision;
          if (valid()) written(name, receipt);
        } catch (error) {
          const failure = error as BridgeError;
          if (!refused(ticket, failure)) ctx.unknown(unknownWrite);
          else ctx.fail(failure.code.endsWith("_conflict") ? conflict : interrupted);
        } finally {
          if (valid() && owner === workspace) show(edit.read()?.reason ?? edit.problem() ?? applied);
        }
      } }) });
      show(edit.read()?.reason ?? "");
    }
    return { value: stored?.raw.rename ?? row.display_name, change, flush: edit.flush };
  }

  type Command = { state: "active" | "archived" | "absent" };
  const category = "stars-directory-" + kind;
  function commandEdit(target: TemplateTarget, ack: Negotiated, revision: string) {
    return openEdit<Command>({ ...target, kind: category, persistent: ack.mode === "persistent",
      resource: resourceKey(target), location: [t("群星目录", "Stars catalog"), target.workspace,
        scopeLabels[target.scope], target.id].join(" · ") }, revision);
  }

  function update(rows: Resource[] = []) {
    const { workspace, connection, generation } = session;
    if (owner !== workspace || unknown) show("");
    unknown = false;
    const readable = () => session.allows(kind === "profile" ? "profile_get" : "workflow_get") && session.allows("get_command_receipt");
    if (connection.status !== "connected" || !readable()) return;
    const ack = connection.negotiated;
    const current = () => session.connection === connection && session.generation === generation && session.workspace === workspace
      && connection.negotiated === ack && readable();
    // Upgrades and restores can remove their own menu entry. A deleted or
    // archived row may also have lost its editor. Keep the original address
    // for the queue and take the physical creation ID from the frozen input.
    const special = kind === "workflow" ? "upgrade" : "restore";
    const persistent = ack.mode === "persistent";
    const checks: { label: string; verify(): void }[] = [];
    const targets = [...retainedTargets(category, persistent).filter(item => !item.draftId).map(item => ({ ...item, command: true })),
      ...retainedTargets(kind, persistent).filter(item => !item.draftId.startsWith("preset:")).map(item => ({ ...item, command: false }))];
    for (const address of targets) {
      if (!Object.hasOwn(scopeLabels, address.scope)) continue;
      const scope = address.scope as Resource["scope"];
      if (!ownsResource(address.workspace, scope, workspace) || !address.workspace && scope !== "global") continue;
      if (!address.command && !address.draftId && rows.some(row => row.scope === scope && row.state === "active"
        && resourceId(row) === address.id)) continue;
      const key = { workspace: address.workspace ? workspace : "", kind, scope, id: address.id };
      const edit = address.command ? commandEdit(key, ack, "")
        : templateEdit<{ graph?: WorkflowV1; profile?: ProfileV1; rename?: string }>(key, ack, "", address.draftId);
      const pending = edit.read();
      const ticket = pending?.receipt;
      if (!ticket) continue;
      const creating = !!address.draftId && address.draftId !== special;
      if (creating ? pending.base !== "absent" : !/^[0-9a-f]{64}$/.test(pending.base)) continue;
      const raw = pending.raw;
      let state: Command["state"];
      if ("state" in raw) {
        if (!address.command || !["active", "archived", "absent"].includes(raw.state)) continue;
        state = raw.state;
      } else if (address.command) continue;
      else if (typeof raw.rename === "string" && !address.draftId) state = "active";
      else {
        const row = kind === "workflow" ? raw.graph : raw.profile;
        if (!row || row.state !== "active" && row.state !== "archived") continue;
        const id = "workflow_id" in row ? row.workflow_id : row.profile_id;
        if (!creating && key.id !== id || address.draftId === special && row.state !== "active") continue;
        key.id = id;
        state = row.state;
      }
      if (!validBusinessId(key.id) || unresolvedEdit(resourceKey(key)) !== ticket.request_id) continue;
      const operation = !address.command || state === "active" ? "save" : state === "absent" ? "delete" : "archive";
      if (ticket.method !== kind + "_" + operation) continue;
      checks.push({
        label: [unknownWrite, scopeLabels[key.scope], key.id, pending.base, ticket.request_id].join(" · "),
        verify() {
          if (!current() || edit.pending() || edit.read()?.receipt?.request_id !== ticket.request_id) return;
          edit.verify(async ctx => {
            try {
              if (!current() || ctx.base !== pending.base || ctx.generation !== pending.generation) return ctx.unknown(unknownWrite);
              const result = await originalReceipt(ticket, key, state, operation);
              if (!result || !current()) return ctx.unknown(unknownWrite);
              let text = applied;
              if (result.receipt) {
                const file = await readBack(key, result.receipt);
                if (!current()) return ctx.unknown(unknownWrite);
                if (file === "conflict") {
                  pauseConflict(ctx, edit);
                  text = completedConflict;
                } else ctx.applied(result.receipt.revision);
              } else {
                ctx.fail(interrupted);
                text = interrupted + " · " + result.error;
                if (address.command) window.setTimeout(() => { if (edit.read()?.generation === ctx.generation) edit.discard(); }, 0);
              }
              update(rows);
              if (!unknown) show(text);
              reload();
            } catch {
              ctx.unknown(unknownWrite);
            }
          });
        },
      });
    }
    if (!checks.length) return;
    unknown = true;
    owner = workspace;
    function display(index: number) {
      const item = checks[index];
      show(item.label, t("查询原请求回执", "Check original receipt"), item.verify);
      nextReceipt.hidden = checks.length === 1;
      nextReceipt.onclick = () => { if (current()) display((index + 1) % checks.length); };
    }
    display(0);
  }
  async function commit(row: T, change: Change) {
    const { workspace, connection, generation } = session;
    if (busy || !allowed() || connection.status !== "connected") return;
    if (locked(row)) return show(t("请先核实原写入。", "Verify the original write first."));
    const key = targetOf(row);
    const { id, scope } = key;
    const { display_name: name, revision } = row;
    const deletion = change === "delete";
    const archiving = change === "archive";
    const ack = connection.negotiated;
    const edit = commandEdit(key, ack, revision);
    const here = () => connection === session.connection && session.workspace === workspace && session.generation === generation;
    const ready = () => here() && allowed() && !direct.locks.has(resourceKey(key)) && (!deletion || !blocked(row));
    const params = { ...physical(workspace, scope), expected_revision: revision };
    const state = deletion ? "absent" : archiving ? "archived" : "active";
    owner = workspace;
    busy = true;
    let receipt: Receipt;
    try {
      const lower = archiving ? undefined : await lowerVersion(workspace, deletion ? row : { ...row, state: "active" });
      if (!ready() || (deletion || lower) && !await confirmation(row, deletion, lower) || !ready()) return;
      receipt = await dispatchEdit(edit, { state }, async ctx => {
        const current = () => ctx.current() && ready();
        let ticket: GetCommandReceiptParams | undefined;
        const write = { ack, current, remember(value: GetCommandReceiptParams) { ctx.remember(value); ticket = value; } };
        try {
          if (!current()) throw { code: "write_not_submitted" };
          if (!archiving && JSON.stringify(await lowerVersion(workspace, deletion ? row : { ...row, state: "active" })) !== JSON.stringify(lower))
            throw { code: "conflict" };
          let value: Receipt;
          if (deletion) value = kind === "workflow"
            ? await workflow_delete({ ...write, params: { ...params, workflow_id: id } })
            : await profile_delete({ ...write, params: { ...params, profile_id: id } });
          else if (archiving) value = kind === "workflow"
            ? await workflow_archive({ ...write, params: { ...params, workflow_id: id } })
            : await profile_archive({ ...write, params: { ...params, profile_id: id } });
          else {
            const file = await read(workspace, row, id);
            if (!("workflow" in file) || file.revision !== revision || file.workflow.state !== row.state
                || direct.writePending(workspace, file)) throw { code: "conflict" };
            value = await workflow_save({ ...write, params: { ...params, workflow_id: id, workflow: { ...file.workflow, state: "active" } } });
          }
          if (!here() || (value.state ?? value.revision) !== state || value.scope !== scope
            || ("workflow_id" in value ? value.workflow_id : value.profile_id) !== id) throw { code: "run_unresolved" };
          const file = await readBack(key, value);
          if (!here()) throw { code: "run_unresolved" };
          if (file === "conflict") throw completedConflict;
          ctx.applied(value.revision);
          return value;
        } catch (error) {
          if (error === completedConflict) pauseConflict(ctx, edit);
          else if (refused(ticket, error as BridgeError)) ctx.fail(interrupted);
          else ctx.unknown(unknownWrite);
          throw error;
        }
      });
    } catch (error) {
      if (error === completedConflict) {
        if (here()) {
          show(completedConflict);
          reload();
        }
        return;
      }
      if (!edit.read()?.receipt) edit.discard();
      if (here()) show(deletion && blocked(row) ? t("仍有任务未结束或正在核查，请查看群星首页。", "Tasks are active or still being checked. See Stars home.")
        : interrupted + " · " + (error as BridgeError).code);
      return;
    } finally {
      busy = false;
      update();
    }
    if (!here()) return;
    if (archiving) {
      const archived = { ...row, revision: receipt.revision, state: "archived" as const };
      show(t("已归档「" + name + "」", "Archived “" + name + "”"), t("撤销", "Undo"), () => {
        if (here()) switchTo(() => void commit(archived, "restore"));
      });
    } else show((deletion ? t("已永久删除", "Permanently deleted") : t("已恢复", "Restored")) + " · " + name);
    changed(row, receipt);
  }

  return { commit, rename, update, locked, get busy() { return busy; } };
}
