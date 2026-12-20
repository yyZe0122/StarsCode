import { canConfigureACP } from "./bridge";
import { invalid, validProgram } from "./first-setup";
import { t } from "./i18n";
import { draftSection } from "./settings-draft";
import { filePicker } from "./path-picker";
import { element } from "./turn";
import type { Negotiated, OfficialProviderFields, ProviderFields, ProviderView } from "./types";

export const commandPresets = {
  opencode: { name: "OpenCode", args: ["acp"] },
  "github-copilot": { name: "GitHub Copilot CLI", args: ["--acp", "--stdio"] },
  "gemini-cli": { name: "Gemini CLI", args: ["--acp"] },
  "local-command": { name: t("自定义程序", "Custom program"), args: [] },
};

export const managedByProgram = t("由程序管理", "Managed by the program");
export const commandUnavailable = t("此 Core 不支持配置本机 ACP 程序。请重新连接后再保存。",
  "This Core cannot configure local ACP programs. Reconnect before saving.");

// Quote each distinct string, including empty arguments. Make direction controls visible.
export function commandPreview(program: string, args: string[]) {
  return JSON.stringify([program, ...args], null, 2).replace(/\p{Cf}/gu, c =>
    c.split("").map(unit => "\\u" + unit.charCodeAt(0).toString(16).padStart(4, "0")).join(""));
}

export function commandFields(connection: () => Negotiated | undefined, saved?: ProviderView) {
  const root = element("fieldset", "", "acp-command");
  const program = element("input");
  program.placeholder = t("本机 .exe 的绝对路径", "Absolute path to a local .exe");
  program.autocomplete = "off";
  program.spellcheck = false;
  const path = element("label", t("ACP 程序或解释器", "ACP program or interpreter"));
  path.append(program);
  const picker = filePicker(program, connection, "acp");
  const rows = element("div", "", "acp-arguments");
  const add = element("button", t("添加参数", "Add argument"), "quiet");
  add.type = "button";
  const preview = element("pre", "", "acp-preview");
  const confirm = element("label", "", "acp-trust");
  const trust = element("input");
  trust.type = "checkbox";
  confirm.append(trust, t("我信任上面这个程序和这组参数", "I trust this program with these exact arguments"));
  const warning = element("p", "", "warning");
  root.append(path, picker.button, picker.status,
    element("p", t("使用 Node.js 或 Python 时，在第一项参数选择适配器脚本或填写绝对路径。每项单独传递，保留空格和引号，不经 Shell。",
      "For Node.js or Python, choose the adapter script or enter its absolute path as the first argument. Each argument is passed literally, including spaces and quotes, without a shell."), "setup-hint"),
    rows, add, element("h4", t("核对程序和参数", "Review program and arguments")), preview,
    element("p", t("登录和权限由程序管理。检查和对话会以当前系统用户权限运行程序，可读取本机登录和项目配置。参数保存在本机，请勿填入密钥。",
      "The program manages sign-in and permissions. Checks and chats run as your OS user and may read local sign-in and project settings. Arguments are stored locally. Keep secrets out."), "warning"),
    confirm, warning);
  let trusted = "";
  let owner: Negotiated | undefined;
  let original = saved && commandPreview(saved.executable!, saved.acp_args ?? []);
  // Preserve saved CRLF in untouched entries despite textarea newline normalization.
  const values = new Map<HTMLTextAreaElement, { value: string; file: typeof picker; remove: HTMLButtonElement }>();
  const args = () => [...values].map(([field, { value }]) => field.value === field.defaultValue.replace(/\r\n?/g, "\n") ? value : field.value);
  const signature = () => commandPreview(program.value, args());
  function sync() {
    const available = canConfigureACP(connection());
    picker.sync();
    for (const { file } of values.values()) file.sync();
    warning.hidden = available;
    warning.textContent = available ? "" : commandUnavailable;
  }
  function changed() {
    trusted = "";
    owner = undefined;
    trust.checked = false;
    trust.setCustomValidity("");
    const text = signature();
    preview.textContent = text;
    confirm.hidden = text === original;
    sync();
  }
  program.oninput = changed;
  trust.oninput = event => {
    trusted = event.isTrusted && trust.checked && preview.textContent === signature() ? signature() : "";
    owner = trusted ? connection() : undefined;
    trust.checked = !!trusted;
  };
  function append(value: string) {
    const row = element("div", "", "acp-argument");
    const field = element("textarea");
    field.rows = 1;
    field.defaultValue = value;
    field.oninput = changed;
    field.autocomplete = "off";
    field.spellcheck = false;
    const file = filePicker(field, connection, "acp");
    const remove = element("button", t("移除", "Remove"), "danger-outline");
    values.set(field, { value, file, remove });
    remove.type = "button";
    remove.onclick = () => {
      values.delete(field);
      row.remove();
      numberRows();
      program.dispatchEvent(new Event("input", { bubbles: true }));
      add.focus();
    };
    row.append(field, file.button, remove, file.status);
    rows.append(row);
    return field;
  }
  function numberRows() {
    let n = 0;
    for (const [field, { file, remove }] of values) {
      const name = t("参数 ", "Argument ") + (++n);
      field.setAttribute("aria-label", name);
      field.placeholder = name;
      file.button.setAttribute("aria-label", t("选择文件作为", "Choose a file for ") + name);
      remove.setAttribute("aria-label", t("移除", "Remove ") + name);
    }
  }
  add.onclick = () => {
    const field = append("");
    numberRows();
    program.dispatchEvent(new Event("input", { bubbles: true }));
    field.focus();
  };
  function reset(items: string[]) {
    picker.status.textContent = "";
    program.value = saved?.executable ?? "";
    values.clear();
    rows.replaceChildren();
    items.forEach(append);
    numberRows();
    changed();
  }
  reset(saved?.acp_args ?? []);
  draftSection(root, "command", () => signature() === original ? "" : signature(), data => {
    const [path, ...items] = JSON.parse(data);
    reset(items);
    program.value = path;
    changed();
  });

  function authorized(ack: Negotiated | undefined, program: string, args: string[]) {
    return !!ack && ack === owner && trust.checked && trusted === commandPreview(program, args)
      && trusted === preview.textContent && trusted === signature();
  }
  function read(): OfficialProviderFields | undefined {
    if (!canConfigureACP(connection())) return invalid(program, commandUnavailable);
    if (!validProgram("acp", program.value) || !/\.exe$/i.test(program.value) || /[\0\p{Cs}]/u.test(program.value)) {
      return invalid(program, t("请输入本机 .exe 的绝对路径，不能含 .. 路径段。", "Use an absolute path to a local .exe without .. segments."));
    }
    const literal = args();
    if (literal.some(value => /[\0\p{Cs}]/u.test(value))) {
      return invalid(program, t("参数含空字符或无效文本。", "An argument contains a NUL or invalid text."));
    }
    const text = commandPreview(program.value, literal);
    if (text === original) return {};
    if (!authorized(connection(), program.value, literal)) {
      changed();
      return invalid(trust, t("请核对并勾选信任这组程序和参数。", "Review and confirm trust in this program and its arguments."));
    }
    return { driver: "acp", acp_profile: "local-command", auth_mode: "local", executable: program.value, acp_args: literal };
  }
  function confirmed(fields: ProviderFields) {
    if (fields.acp_args) original = commandPreview(fields.executable!, fields.acp_args);
    // An acknowledgement covers its submitted command only. In-flight edits
    // must be reviewed against the newly verified configuration.
    changed();
  }
  return { root, program, reset, sync, read, authorized, confirmed, revoke: changed };
}
