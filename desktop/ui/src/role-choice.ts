import { supportsMethod } from "./protocol-helpers";
import { config_apply, config_get } from "./bridge";
import { businessIdHint, setupBusinessIdInput, validBusinessId } from "./business-id";
import { choiceButton, createChoice, type ChoiceItem } from "./choice";
import { t } from "./i18n";
import { configEdit, sensitiveText } from "./settings-draft";
import { completedConflict, editReceipt, readConfigReceipt } from "./edit-receipt";
import type { Edit } from "./edit-queue";
import { element } from "./turn";
import type { BridgeError, ConfigFile, Negotiated } from "./types";

// No revision, permissions or callbacks survive a menu or connection.
interface RoleRegistration { value: string; pending: boolean }
export interface RoleDraft {
  roleRegistration?: RoleRegistration;
}

export interface RoleChoiceOptions {
  ack: Negotiated;
  owner: RoleDraft;
  workspace?: string;
  objectId?: string;
  value: string | (() => string);
  current(): boolean;
  onPick(role: string): void;
  allowWeb?: boolean | (() => boolean);
  label?: string;
}

const builtins = new Map([
  ["general", t("通用", "General")], ["explore", t("探索 · 只读", "Explore · read-only")], ["web", t("网页 · 仅子任务", "Web · subtasks only")],
]);

export function canManageRoles(ack: Negotiated) {
  return supportsMethod(ack, "config_apply");
}

export async function readRoles() {
  const result = await config_get({ params: { roles: true } });
  if (result.state !== "editable" || !result.roles) throw new Error();
  return { roles: result.roles, revision: result.saved_revision, view: result };
}

const unverified = t("无法核实登记结果。请先重读，勿重复提交。", "Registration unverified. Reload before submitting again.");
const registrationHint = businessIdHint + t(" 登记会立即写入本机配置。", " Registration writes to local settings immediately.");
const exists = (roles: string[], value: string) => roles.includes(value) || builtins.has(value);
function roleStatus(roles: string[], value: string) {
  return exists(roles, value) ? t("已核实此职责存在。", "This role exists.")
    : t("重读后未找到此职责。请核对配置，未自动重试。", "Role not found after reloading. Check settings. No automatic retry.");
}

// The retired template has no picker or write guard on the new connection.
export function showRoleCheck(container: HTMLElement, registration: RoleRegistration, current: () => boolean) {
  const { value, pending } = registration;
  const status = element("p");
  status.setAttribute("role", "status");
  const retry = choiceButton(t("重读职责", "Reload roles"));
  const name = element("pre", value, "profile-prompt");
  name.tabIndex = 0;
  container.append(element("strong", pending ? t("登记时填写的职责原名", "Role name entered for registration") : t("保留的新职责草稿", "Retained role draft")),
    name, status, retry, element("p", t("此模板只读。请从目录重新打开编辑器，手动选择职责。",
      "This template is read-only. Reopen the editor from the catalog and select the role manually.")));
  const live = () => status.isConnected && current();
  async function check() {
    if (!live() || retry.disabled) return;
    retry.disabled = true;
    status.textContent = t("正在核实职责…", "Checking role…");
    try {
      const { roles } = await readRoles();
      if (live()) status.textContent = roleStatus(roles, value);
    } catch {
      if (live()) status.textContent = unverified;
    } finally {
      if (live()) retry.disabled = false;
    }
  }
  retry.onclick = check;
  if (!validBusinessId(value)) {
    retry.hidden = true;
    status.textContent = businessIdHint;
  } else if (!current()) {
    retry.disabled = true;
    status.textContent = t("请在原工作区恢复配置管理权限后核实。", "Restore configuration access in the original workspace to verify this role.");
  } else void check();
}

export function createRoleChoice(options: RoleChoiceOptions) {
  const { ack, owner } = options;
  const manage = () => canManageRoles(ack);
  const web = () => typeof options.allowWeb === "function" ? options.allowWeb() : !!options.allowWeb;
  let roles: string[] = [];
  const items = () => {
    const result: ChoiceItem[] = [];
    for (const [value, detail] of builtins) {
      if (value !== "web" || web()) result.push({ value, label: detail + " · " + value });
    }
    if (manage()) for (const value of roles) result.push({ value, label: value, group: t("已登记", "Registered") });
    return result;
  };
  const created = element("small", "", "choice-receipt");
  const field = createChoice({
    items, value: options.value, current: options.current, label: options.label ?? t("职责", "Role"),
    onPick(role) {
      delete owner.roleRegistration;
      created.textContent = "";
      options.onPick(role);
    },
    onOpen({ search, extra, current, refresh, pick }) {
      roles = [];
      refresh();
      const status = element("p");
      status.setAttribute("role", "status");
      extra.append(status);
      if (!manage()) {
        status.textContent = t("缺少配置管理权限，只列内置职责。", "Only built-in roles are available without configuration access.");
        if (owner.roleRegistration) status.textContent += t(" 新职责草稿已保留，请恢复权限后重开核实。", "New role draft retained. Reopen to verify once access is restored.");
        return;
      }
      const live = () => current() && manage();
      const retry = choiceButton(t("重读职责", "Reload roles"));
      const add = choiceButton(t("新建职责", "New role"));
      const input = element("input");
      setupBusinessIdInput(input);
      input.autocomplete = "off";
      input.spellcheck = false;
      input.placeholder = t("职责原名", "Exact role name");
      input.setAttribute("aria-label", input.placeholder);
      const save = choiceButton(t("登记并选用", "Register and select"), "primary");
      const editor = element("div", "", "line");
      editor.hidden = !owner.roleRegistration;
      input.value = owner.roleRegistration?.value ?? "";
      let handle: Edit<{ value: string }> | undefined;
      const discard = choiceButton(t("放弃此稿", "Discard draft"));
      discard.onclick = () => {
        if (!live() || busy || !handle?.discard()) return;
        delete owner.roleRegistration;
        editor.hidden = true;
        input.value = "";
        status.textContent = "";
        render();
      };
      editor.append(input, save, discard);
      extra.append(retry, add, editor);
      let revision = "";
      let file: ConfigFile | null = null;
      let busy = false;
      function render() {
        retry.hidden = busy || !!revision && editor.hidden;
        add.hidden = !editor.hidden || !revision;
        input.disabled = busy || !!owner.roleRegistration?.pending;
        const value = input.value;
        discard.disabled = busy || !!handle?.read()?.receipt;
        save.disabled = input.disabled || !!handle?.blocked() || !revision || !validBusinessId(value) || value === "web" && !web();
        save.textContent = exists(roles, value) ? t("选用已有职责", "Use existing role") : t("登记并选用", "Register and select");
      }
      async function read() {
        if (!live()) return;
        const registration = owner.roleRegistration;
        busy = true;
        revision = "";
        roles = [];
        refresh();
        render();
        status.textContent = registration?.pending ? t("正在核实登记结果…", "Checking registration…") : t("正在读取职责…", "Loading roles…");
        try {
          const result = await readRoles();
          if (!live()) return;
          file = result.view.active_file;
          handle = configEdit(ack, options.workspace ?? "", result.view, "registration", options.objectId ?? "profile");
          const draft = handle.read();
          if (draft) {
            input.value = draft.raw.value ?? "";
            owner.roleRegistration = { value: input.value, pending: !!draft.receipt };
            editor.hidden = false;
          } else if (owner.roleRegistration) {
            delete owner.roleRegistration;
            input.value = "";
            editor.hidden = true;
          }
          revision = result.revision;
          roles = result.roles;
          refresh();
          if (draft?.receipt) status.textContent = unverified;
          else if (draft?.base && draft.base !== revision) status.textContent = t("配置已变化。请核对后放弃旧稿并重新登记。", "Settings changed. Review, discard the old draft and register again.");
          else status.textContent = draft?.reason ?? "";
        } catch {
          if (live()) status.textContent = registration?.pending ? unverified
            : t("无法读取职责。请核对本机配置。", "Could not load roles. Check local settings.");
        } finally {
          if (live()) {
            busy = false;
            render();
          }
        }
      }
      retry.onclick = () => {
        if (busy || !live()) return;
        const draft = handle?.read();
        const ticket = draft?.receipt;
        if (!ticket) return void read();
        handle!.verify(async ctx => {
          const receipt = await editReceipt(ticket);
          if (receipt?.error) ctx.fail(registrationHint);
          else if (receipt?.config) {
            if (!draft.config?.role || draft.config.role !== draft.raw.value) return ctx.unknown(unverified);
            const latest = await readConfigReceipt(receipt.config, draft.config);
            if (!latest) return ctx.unknown(unverified);
            if (latest === "conflict") {
              ctx.fail(completedConflict);
              if (live()) {
                await read();
                if (live()) status.textContent = completedConflict;
              }
              return;
            }
            ctx.applied(latest.saved_revision);
          } else return ctx.unknown(unverified);
          if (live()) await read();
        });
      };
      setupBusinessIdInput(search);
      function edit() {
        if (!live() || input.disabled) return;
        owner.roleRegistration = { value: input.value, pending: false };
        const raw = { value: input.value };
        handle?.change(raw, sensitiveText(input.value) ? undefined : raw, { reason: registrationHint });
        status.textContent = handle?.read()?.reason ?? registrationHint;
        render();
      }
      add.onclick = () => {
        if (!live() || busy) return;
        editor.hidden = false;
        input.value = search.value;
        edit();
        input.focus();
      };
      input.oninput = edit;
      save.onclick = async event => {
        if (!event.isTrusted || event.detail > 1 || !live() || busy || save.disabled || !revision) return;
        const role = input.value;
        if (!validBusinessId(role) || role === "web" && !web()) return;
        if (!handle || handle.blocked()) return;
        if (exists(roles, role)) {
          if (handle.discard()) pick(role);
          return;
        }
        if (handle.read()?.base !== revision) {
          status.textContent = t("基准已变化。请核对后放弃旧稿并重新登记。", "The baseline changed. Review and discard the stale draft before registering.");
          return;
        }
        const expected_revision = revision;
        const registration = { value: role, pending: true };
        owner.roleRegistration = registration;
        const valid = () => live() && owner.roleRegistration === registration && revision === expected_revision && role === input.value;
        busy = true;
        render();
        status.textContent = t("正在登记职责…", "Registering role…");
        const raw = { value: role }, edit = handle;
        edit.change(raw, sensitiveText(role) ? undefined : raw, { immediate: true, cancelled() {
          registration.pending = false;
          busy = false;
          if (live()) {
            status.textContent = t("登记未提交，请核对配置版本。", "Registration not submitted. Check the settings revision.");
            render();
          }
        }, run: async ctx => {
          let success = false;
          try {
            const result = await config_apply({ ack, current: () => valid() && ctx.current(),
              remember: ticket => ctx.remember(ticket, { file, role }),
              params: { expected_revision, ops: [{ op: "add_role", role }] } });
            const latest = await readConfigReceipt(result, { file, role });
            if (!latest) throw { code: "run_unresolved" };
            if (latest === "conflict") return ctx.fail(completedConflict);
            ctx.applied(latest.saved_revision);
            success = true;
            if (!valid()) return;
            roles = latest.roles!;
            pick(role);
            created.textContent = t("已登记职责 · ", "Registered role · ") + role;
            created.title = result.saved_revision;
          } catch (error) {
            const code = (error as BridgeError)?.code;
            if (edit.read()?.receipt && (!code || ["run_unresolved", "storage_error", "protocol_error", "invalid_result"].includes(code))) {
              ctx.unknown(unverified);
            } else ctx.fail(t("登记未生效，请核对名称和配置版本。", "Registration failed. Check the name and settings revision."));
          } finally {
            if (!success && valid()) {
              busy = false;
              registration.pending = !!edit.read()?.receipt;
              status.textContent = edit.read()?.reason ?? unverified;
              render();
            }
          }
        } });
      };
      void read();
    },
  });
  field.root.append(created);
  return field;
}
