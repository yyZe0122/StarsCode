import { t, locale } from "./i18n";
import { validSecret } from "./setup-models";
import { config_get, credential_delete, credential_set, type WriteGuard } from "./bridge";
import { credentialStatus, label } from "./provider-editor";
import { element } from "./turn";
import type {
  ConfigApplyParams, ConfigInitParams, ConfigView, CredentialRef, CredentialTarget, CredentialView,
  OptionsFields, OptionsView,
} from "./types";

export interface Binding {
  target: CredentialTarget;
  key: string;
}

export type CredentialSaved = (saved: { provider_id: string; saved_revision: string }) => void;

export function credentialBindings(provider_id: string, options?: OptionsView | OptionsFields) {
  const bindings: Binding[] = [];
  function add(target: CredentialTarget, ref?: CredentialRef | CredentialView) {
    const key = typeof ref === "string" ? ref.slice(5, -1) : ref?.source === "env" && ref.key;
    if (key) bindings.push({ target, key });
  }
  add({ provider_id, field: "apiKey" }, options?.apiKey);
  const headers: Record<string, CredentialView | CredentialRef> = options?.headers ?? {};
  for (const [header, ref] of Object.entries(headers)) {
    add({ provider_id, field: "headers", header }, ref);
  }
  return bindings;
}

// Step two is restricted to references in the actual first submission.
export function submittedBindings(params: ConfigInitParams | ConfigApplyParams) {
  if ("provider" in params) return credentialBindings(params.provider.id, params.provider.fields.options);
  const op = params.ops[0];
  return op.op === "put_provider" ? credentialBindings(op.provider_id, op.fields.options) : [];
}

function fieldName(target: CredentialTarget) {
  return target.field === "apiKey" ? t("API 密钥", "API key") : t("请求头 · ", "Request header · ") + target.header;
}

export function createCredentialEditor(bindings: Binding[], revision: string, secondStep: boolean,
  submit: (deleting: boolean) => void, onCredentialSaved?: CredentialSaved,
  selectDraft?: (binding: Binding, value?: string) => string) {
  const provider_id = bindings[0].target.provider_id;
  const fields = element("fieldset", "", "provider-fields credential-fields");
  const heading = element("legend", secondStep ? t("第 2 步 · 本地凭据（可选）", "Step 2 · Local credentials (optional)") : t("管理本地凭据", "Manage local credentials"));
  heading.append(" · ", element("bdi", provider_id));
  heading.tabIndex = -1;
  const choose = element("select");
  for (const { target, key } of bindings) choose.add(new Option(fieldName(target) + " · " + key));
  const target = label(t("凭据目标", "Credential target"), choose);
  target.hidden = bindings.length === 1;
  const state = element("p", "", "credential-status");
  state.setAttribute("role", "status");
  const hint = element("p", "", "setup-hint");
  const password = element("input");
  password.type = "password";
  password.autocomplete = "new-password";
  password.spellcheck = false;
  const field = label(t("新的本地值", "New local value"), password);
  const save = element("button", "", "primary");
  const remove = element("button", t("清除", "Clear"), "danger-outline");
  remove.title = t("只清除本地值，保留引用", "Clear only the local value and keep the reference");
  const confirm = element("button", t("确认删除本地值", "Confirm deletion"), "danger");
  const cancel = element("button", t("取消", "Cancel"), "model-back");
  save.type = remove.type = cancel.type = confirm.type = "button";
  const warning = element("p", "", "warning");
  const actions = element("div", "", "line");
  const deletion = element("dialog", "", "credential-confirm");
  deletion.setAttribute("aria-label", confirm.textContent!);
  cancel.autofocus = true;
  const buttons = element("div", "", "model-actions");
  buttons.append(cancel, confirm);
  deletion.append(warning, buttons);
  actions.append(save, remove, deletion);
  const controls = element("fieldset");
  controls.append(target, state, hint, field, actions);
  const notice = element("p", "", "warning");
  notice.hidden = true;
  fields.append(heading, notice, controls);
  if (secondStep) fields.append(element("p", t("如只需引用，可跳过这一步。", "Skip this step if you only need references."), "setup-hint"));

  let current: CredentialView[] = [];
  let selected = 0;
  let stale = false;
  let pendingSet: (() => boolean) | undefined;
  function clear() {
    password.value = "";
    password.setCustomValidity("");
    deletion.close();
  }

  function showSelection() {
    clear();
    selected = choose.selectedIndex;
    const { target, key } = bindings[selected];
    const view = current[selected];
    password.value = selectDraft?.(bindings[selected]) ?? "";
    state.textContent = fieldName(target) + " · " + credentialStatus(view);
    hint.classList.toggle("warning", view.process_override);
    hint.textContent = [provider_id + " · " + t("本机 env · ", "Local env · ") + key + " · " + revision.slice(0, 10),
      view.process_override && (view.local_set ? t("本地已设置", "Set locally") : t("本地未设置", "Not set locally")),
      view.process_override && t("更新或清除本地值不会改变优先使用的进程环境变量。",
        "The process override still takes priority after updating or clearing the local value."),
      t("共享键须先解除其他引用。", "Remove other references before changing a shared key.")].filter(Boolean).join("\n");
    password.placeholder = target.field === "headers" ? t("完整请求头值，含所需的认证前缀",
      "Full header value including any required authentication prefix") : t("输入 API 密钥", "Enter API key");
    save.className = view.local_set ? "warning" : "primary";
    save.textContent = view.local_set ? t("确认替换本地值", "Confirm replacement") : t("确认添加本地值", "Confirm addition");
    save.hidden = !password.value;
    save.title = provider_id + " · " + fieldName(target) + " · " + key + " · " + revision;
    remove.disabled = !!password.value;
    remove.hidden = !view.local_set;
  }

  function invalidate() {
    stale = true;
    pendingSet = undefined;
    deletion.close();
    controls.disabled = controls.hidden = true;
    notice.hidden = false;
    notice.textContent = t("版本、连接或凭据目标已变化。请返回目录，重新打开实例并核对引用。",
      "The version, connection or credential target changed. Return to the list, reopen the instance and check the reference.");
  }

  function verify(view: ConfigView) {
    if (stale) return;
    pendingSet = undefined;
    const options = view.provider?.options;
    if (!options || view.state !== "editable" || view.provider?.id !== provider_id
      || view.saved_revision !== revision) return invalidate();
    current = [];
    for (const { target, key } of bindings) {
      const ref = target.field === "apiKey" ? options.apiKey : options.headers?.[target.header];
      if (ref?.source !== "env" || ref.key !== key) return invalidate();
      current.push(ref);
    }
    controls.disabled = controls.hidden = false;
    showSelection();
  }

  choose.oninput = choose.onchange = showSelection;
  remove.onclick = () => {
    deletion.close();
    warning.textContent = (locale === "zh-CN"
      ? `只删除本机 env 中的 ${bindings[selected].key}，不会解除引用，也不影响进程环境覆盖。`
      : `Only ${bindings[selected].key} will be removed from the local env file. References and process environment overrides will remain.`);
    deletion.showModal();
  };
  cancel.onclick = () => deletion.close();
  save.onclick = (event) => { if (event.isTrusted && event.detail <= 1 && !save.hidden) submit(false); };
  confirm.onclick = (event) => { if (event.isTrusted && event.detail <= 1 && deletion.open) submit(true); };

  function rejectValue() {
    password.setCustomValidity((secondStep ? t("配置已保存，凭据未保存。", "Configuration saved. Credentials not saved. ") : "") + t("请重新输入非空单行值，不含首尾空白或空字符。",
      "Enter a nonempty single line without leading or trailing whitespace or NUL characters."));
    password.reportValidity();
  }
  // A single-line password field strips line breaks before input fires.
  password.onpaste = password.ondrop = (event: ClipboardEvent | DragEvent) => {
    const source = "clipboardData" in event ? event.clipboardData : event.dataTransfer;
    const text = source?.getData("text/plain");
    if (text && !/[\0\r\n]/.test(text)) return;
    event.preventDefault();
    rejectValue();
  };

  function write(deleting: boolean, guard: WriteGuard) {
    if (fields.disabled || controls.disabled || (deleting ? !deletion.open : save.hidden)) return;
    if (selected !== choose.selectedIndex) return showSelection();
    const binding = bindings[selected];
    const { target, key } = binding;
    const before = current[selected];
    const valid = () => guard.current() && !stale && bindings[choose.selectedIndex] === binding;
    async function preflight() {
      const latest = await config_get({ params: { provider_id } });
      const options = latest.provider?.options;
      const ref = target.field === "apiKey" ? options?.apiKey : options?.headers?.[target.header];
      if (!valid() || latest.state !== "editable" || latest.saved_revision !== revision || latest.provider?.id !== provider_id
        || ref?.source !== "env" || ref.key !== key || ref.local_set !== before.local_set
        || ref.process_override !== before.process_override) throw { code: "config_conflict" };
    }
    const params = { expected_revision: revision, target, key };
    const name = fieldName(target) + " · " + key;
    if (deleting) {
      pendingSet = undefined;
      deletion.close();
      state.textContent = fieldName(target) + t(" · 删除结果待核实", " · Deletion unconfirmed");
      return { binding, name, pending: preflight().then(() => credential_delete({ ...guard, params, current: valid })) };
    }
    const value = password.value;
    if (!validSecret(value)) return rejectValue();
    pendingSet = valid;
    state.textContent = fieldName(target) + t(" · 保存结果待核实", " · Save unconfirmed");
    return { binding, name, pending: preflight().then(() => credential_set({ ...guard, params: { ...params, value },
      current: () => valid() && password.value === value })) };
  }
  password.oninput = event => {
    deletion.close();
    selectDraft?.(bindings[selected], password.value);
    password.setCustomValidity("");
    save.hidden = !password.value || !!(event as InputEvent)?.isComposing;
    remove.disabled = !!password.value;
  };
  controls.disabled = controls.hidden = true;
  return {
    fields, heading, params: { provider_id }, secondStep, single: bindings.length === 1, clear, verify, invalidate, write,
    suspend: () => deletion.close(),
    binding: () => bindings[selected],
    value: () => password.value,
    ready: () => !stale && !controls.disabled && !password.value && !deletion.open,
    hasSecret: () => !!password.value,
    // Called only on a write receipt. Never infer a successful replacement
    // from local_set on a later verification read.
    saved(next: string) {
      clear();
      revision = next;
      const accepted = pendingSet?.();
      pendingSet = undefined;
      state.textContent = t("正在核对已保存的凭据目标…", "Verifying saved credential target…");
      if (!accepted) return;
      const saved = { provider_id, saved_revision: next };
      onCredentialSaved?.(saved);
      return saved;
    },
  };
}
