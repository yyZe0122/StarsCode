import { t, locale } from "./i18n";
import { credential_delete, credential_set, type WriteGuard } from "./bridge";
import { label, source } from "./provider-editor";
import { element } from "./turn";
import type {
  ConfigApplyParams, ConfigInitParams, ConfigView, CredentialRef, CredentialTarget, CredentialView,
  OptionsFields, OptionsView,
} from "./types";

interface Binding {
  target: CredentialTarget;
  key: string;
}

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
  submit: (deleting: boolean) => void) {
  const provider_id = bindings[0].target.provider_id;
  const fields = element("fieldset", "", "provider-fields credential-fields");
  const heading = element("legend", secondStep ? t("第 2 步 · 本地凭据（可选）", "Step 2 · Local credentials (optional)") : t("管理本地凭据", "Manage local credentials"));
  heading.append(" · ", element("bdi", provider_id));
  heading.tabIndex = -1;
  const choose = element("select");
  for (const { target, key } of bindings) choose.add(new Option(fieldName(target) + " · " + key));
  const state = element("p", "", "setup-hint");
  const password = element("input");
  password.type = "password";
  password.autocomplete = "new-password";
  password.spellcheck = false;
  const field = label(t("新的本地值", "New local value"), password);
  const save = element("button", "", "primary");
  const remove = element("button", t("删除本地值…", "Delete local value…"), "quiet");
  const confirm = element("button", t("确认删除本地值", "Confirm deletion"), "quiet delete-check");
  const cancel = element("button", t("取消", "Cancel"), "model-back");
  const warning = element("p", "", "warning");
  const actions = element("div", "", "line");
  const deletion = element("div", "", "model-actions");
  deletion.append(cancel, confirm);
  actions.append(save, remove, deletion);
  const controls = element("fieldset");
  controls.append(label(t("凭据目标", "Credential target"), choose), state, field, warning, actions);
  const notice = element("p", "", "warning");
  notice.hidden = true;
  fields.append(heading, notice, controls, element("p",
    t("逐项保存到本机 env。进程环境优先。只使用引用可直接返回目录。",
      "Save each value to the local env file. Process environment variables take priority. If you only need references, return to the list."), "setup-hint"));

  let current: CredentialView[] = [];
  let selected = 0;
  let stale = false;
  function clear() {
    password.value = "";
    password.setCustomValidity("");
    deletion.hidden = warning.hidden = true;
    field.hidden = save.hidden = false;
  }

  function showSelection() {
    clear();
    selected = choose.selectedIndex;
    const { target } = bindings[selected];
    const view = current[selected];
    state.textContent = fieldName(target) + " · " + source(view);
    password.placeholder = target.field === "headers" ? t("完整请求头值，含所需的认证前缀",
      "Full header value including any required authentication prefix") : t("输入 API 密钥", "Enter API key");
    save.textContent = view.local_set ? t("更新本地值", "Update local value") : t("保存本地值", "Save local value");
    remove.hidden = !view.local_set;
  }

  function invalidate() {
    stale = true;
    clear();
    controls.disabled = controls.hidden = true;
    notice.hidden = false;
    notice.textContent = t("版本、连接或凭据目标已变化。请返回目录，重新打开实例并核对引用。",
      "The version, connection or credential target changed. Return to the list, reopen the instance and check the reference.");
  }

  function verify(view: ConfigView) {
    if (stale) return;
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
    clear();
    field.hidden = save.hidden = remove.hidden = true;
    deletion.hidden = warning.hidden = false;
    warning.textContent = (locale === "zh-CN"
      ? `只删除本机 env 中的 ${bindings[selected].key}，不会解除引用，也不影响进程环境覆盖。`
      : `Only ${bindings[selected].key} will be removed from the local env file. References and process environment overrides will remain.`);
    cancel.focus();
  };
  cancel.onclick = () => { showSelection(); remove.focus(); };
  fields.onkeydown = event => {
    if (event.key !== "Escape" || deletion.hidden) return;
    event.preventDefault();
    if (!event.isComposing && event.keyCode !== 229 && !event.repeat) cancel.click();
  };
  save.onclick = (event) => { if (event.detail <= 1) submit(false); };
  confirm.onclick = (event) => { if (event.detail <= 1) submit(true); };

  function rejectValue() {
    clear();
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
    if (fields.disabled || controls.disabled || (deleting ? deletion.hidden : save.hidden)) return;
    if (selected !== choose.selectedIndex) return showSelection();
    const binding = bindings[selected];
    const { target, key } = binding;
    const current = () => guard.current() && !stale && bindings[choose.selectedIndex] === binding;
    const params = { expected_revision: revision, target, key };
    const name = fieldName(target) + " · " + key;
    if (deleting) {
      clear();
      return { binding, name, pending: credential_delete({ params, ack: guard.ack, current }) };
    }
    const value = password.value;
    if (!value || value.trim() !== value || /[\0\r\n]/.test(value)) return rejectValue();
    clear();
    return { binding, name, pending: credential_set({ params: { ...params, value }, ack: guard.ack, current }) };
  }
  password.oninput = () => password.setCustomValidity("");
  controls.disabled = controls.hidden = true;
  return {
    fields, heading, params: { provider_id }, secondStep, clear, verify, invalidate, write,
    ready: () => !stale && !controls.disabled && !password.value && deletion.hidden,
    hasSecret: () => !!password.value,
    saved(next: string) { revision = next; },
  };
}
