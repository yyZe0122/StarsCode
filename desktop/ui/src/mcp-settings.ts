import { supportsMethod } from "./protocol-helpers";
import { canManageMCP, config_apply, config_get, mcp_probe } from "./bridge";
import { validBaseURL } from "./first-setup";
import { t } from "./i18n";
import { element, permissionSummary } from "./turn";
import type {
  BridgeError, CredentialRef, CredentialView, MCPConfigView, MCPOperation, MCPProbeReport,
  MCPServerFields, MCPTransport, Negotiated,
} from "./types";
import "./mcp-settings.css";

const transports: Record<MCPTransport, string> = {
  stdio: t("本地 · 标准输入输出", "Local · stdio"),
  remote: t("远程 · 自动选择", "Remote · Auto"),
  http: t("远程 · 流式 HTTP", "Remote · Streamable HTTP"),
  sse: t("远程 · SSE", "Remote · SSE"),
};
const conflict = t("配置已被其他操作修改。请重新读取并核对后再编辑。", "Settings changed elsewhere. Reload and review them before editing.");
const changed = t("连接已变化。请重新读取配置。", "Connection changed. Reload the settings.");
const probeFailure = {
  disabled: t("MCP 或此服务已停用。", "MCP or this server is disabled."),
  credential_unavailable: t("无法读取凭据，请检查环境变量或引用文件。", "Credentials unavailable. Check the environment or referenced file."),
  failed: t("探测失败，请检查启动命令、地址和凭据。", "Probe failed. Check the command, address and credentials."),
  invalid_response: t("服务返回了无效或敏感的工具信息，已隐藏结果。", "The server returned invalid or sensitive tool names. Results hidden."),
};

function button(label: string, run: () => void, className = "") {
  const node = element("button", label, className);
  node.type = "button";
  node.onclick = run;
  return node;
}

function field(label: string, control: HTMLElement) {
  const row = element("label", "", "mcp-field");
  row.append(element("span", label), control);
  return row;
}

function input(value = "", placeholder = "") {
  const node = element("input");
  node.autocomplete = "off";
  node.spellcheck = false;
  node.value = value;
  node.placeholder = placeholder;
  return node;
}

function toggle(label: string, checked: boolean) {
  const control = input();
  control.type = "checkbox";
  control.checked = checked;
  const row = element("label", "", "mcp-toggle");
  row.append(control, label);
  return { control, row };
}

function source(v: CredentialView) {
  const origin = v.source === "env"
    ? [v.key, v.process_override ? t("进程环境", "Process") : v.local_set ? t("本机环境", "Local env") : t("未设置", "Unset")].join(" · ")
    : v.source === "file" ? t("文件引用", "File") : v.source === "literal" ? t("配置内保存", "Inline") : t("无", "None");
  return v.source === "none" ? origin : "•••• · " + origin;
}

// The blank input next to an existing binding means keep its private value.
// Only explicit deletion and a new environment reference produce a patch.
function credentials(local: boolean, saved: Record<string, CredentialView> = {}, dirty: () => void) {
  const root = element("div", "", "mcp-credentials");
  const rows = element("div", "", "mcp-rows");
  const nameLabel = local ? t("变量名", "Variable name") : t("请求头名称", "Header name");
  const keyLabel = t("凭据环境变量", "Credential environment variable");
  const edits = new Map<HTMLElement, { name: HTMLInputElement; key: HTMLInputElement; existing: boolean }>();
  const removed = new Set<string>();

  function add(name = "", value?: CredentialView) {
    const row = element("div", "", "mcp-binding");
    const label = input(name, nameLabel);
    label.readOnly = !!value;
    label.setAttribute("aria-label", nameLabel);
    const key = input("", value ? t("留空保留原值", "Blank keeps current value") : "MCP_TOKEN");
    key.setAttribute("aria-label", keyLabel + (name ? " · " + name : ""));
    const remove = button(t("移除", "Remove"), () => {
      if (value) removed.add(name);
      edits.delete(row);
      row.remove();
      dirty();
    }, "quiet");
    row.append(label, key, remove);
    if (value) row.append(element("small", source(value)));
    rows.append(row);
    edits.set(row, { name: label, key, existing: !!value });
    if (!value) label.focus();
  }
  const addButton = button(local ? t("添加变量", "Add variable") : t("添加请求头", "Add header"), () => {
    add();
    dirty();
  }, "quiet");
  const title = element("div", "", "mcp-line");
  title.append(element("strong", local ? t("进程环境变量", "Process environment") : t("请求头", "Request headers")), addButton);
  root.append(title, element("small", t("右栏填写已有环境变量名。认证头的变量值应包含完整认证前缀。",
    "Enter an existing environment variable on the right. Include the full authorization prefix in its value.")), rows);
  for (const [name, value] of Object.entries(saved)) add(name, value);

  function read() {
    const values: Record<string, CredentialRef> = Object.create(null);
    for (const name of removed) values[name] = "";
    const seen = new Set<string>();
    for (const { name, key, existing } of edits.values()) {
      const id = name.value.trim();
      const ref = key.value.trim();
      const normalized = local ? id : id.toLowerCase();
      if (!(local ? /^[A-Za-z_][A-Za-z0-9_]*$/ : /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/).test(id) || seen.has(normalized)) {
        name.focus();
        return undefined;
      }
      seen.add(normalized);
      if (existing && !ref) continue;
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(ref)) {
        key.focus();
        return undefined;
      }
      values[id] = `{env:${ref}}`;
    }
    return values;
  }
  return { root, read };
}

function toolList(report: MCPProbeReport) {
  const box = element("div", "", "mcp-directory");
  if (report.status !== "ok") {
    box.append(element("p", probeFailure[report.status]));
    return box;
  }
  const count = report.tools.filter(tool => tool.allowed).length;
  box.append(element("strong", t(`可用 ${count} / 共 ${report.tools.length} 个工具`, `${count} of ${report.tools.length} tools allowed`)));
  const list = element("ul");
  for (const tool of report.tools) {
    const item = element("li");
    item.append(element("code", tool.name), element("span", tool.allowed ? t("允许", "Allowed") : t("已过滤", "Filtered"),
      tool.allowed ? "mcp-allowed" : ""));
    list.append(item);
  }
  box.append(list);
  return box;
}

// The host calls open on entry, update when the connection/project changes,
// and checks close() before leaving. No probe or write is triggered on mount.
export function createMCPSettings(root: HTMLElement, connection: () => Negotiated | undefined,
  workspace: () => string, onSaved?: () => void) {
  const panel = element("div", "", "mcp-settings");
  const status = element("p", "", "mcp-status");
  status.setAttribute("role", "status");
  const body = element("fieldset", "", "mcp-body");
  const reload = button(t("重新读取", "Reload"), () => void load());
  const header = element("div", "", "mcp-line");
  header.append(element("h3", t("MCP 服务", "MCP servers")), reload);
  panel.append(header, status, body);
  root.replaceChildren(panel);

  let active = false;
  let generation = 0;
  let owner: Negotiated | undefined;
  let project = "";
  let view: MCPConfigView;
  let selected: string | undefined;
  let busy: "loading" | "writing" | "probing" | undefined;
  let dirty = false;
  let verify = "";

  function notice(text: string, warning = false) {
    status.textContent = text;
    status.classList.toggle("mcp-warning", warning);
  }

  function sync() {
    body.disabled = !!busy || !!verify;
    reload.disabled = !!busy || dirty && !verify;
    reload.textContent = verify ? t("重新读取并核对", "Reload to verify") : t("重新读取", "Reload");
  }

  function freeze(reason: string) {
    verify = reason;
    busy = undefined;
    notice(reason, true);
    sync();
  }

  async function load(savedRevision?: string, probe?: { project: string; server: string }) {
    if (!active || busy === "writing") return;
    const token = ++generation;
    const ack = owner = connection();
    project = workspace();
    busy = undefined;
    dirty = false;
    body.replaceChildren();
    sync();
    if (!ack || !canManageMCP(ack)) {
      notice(verify || t("当前连接不支持 MCP 配置管理。", "MCP settings unavailable on this connection."), true);
      return;
    }
    busy = "loading";
    sync();
    let resume: (() => Promise<void>) | undefined;
    notice(t("正在读取已保存的配置…", "Loading saved settings…"));
    try {
      const next = await config_get({ params: { mcp: true } });
      if (token !== generation) return;
      if (ack !== connection()) return freeze(changed);
      if (next.state !== "editable" || !next.mcp) {
        notice(next.state === "missing" ? t("请先在模型设置中完成首次配置。", "Finish model setup first.")
          : t("配置无效，请修复当前配置文件后重新读取。", "Fix the active configuration file, then reload."), true);
        return;
      }
      view = next;
      verify = "";
      const runProbe = render();
      if (savedRevision && savedRevision !== next.saved_revision) {
        notice(t("保存后配置又有变化。请核对当前内容。", "Settings changed after saving. Review the current values."), true);
      } else {
        notice(savedRevision ? t("配置已保存。", "Settings saved.") : "");
        if (probe && project === probe.project && selected === probe.server) resume = runProbe;
      }
    } catch {
      if (token === generation) notice(savedRevision
        ? t("已保存，重新读取失败。请检查连接。", "Saved. Reload failed. Check the connection.")
        : t("无法读取配置，请检查连接并重新读取。", "Unable to load settings. Check the connection and reload."), true);
    } finally {
      if (token === generation) {
        busy = undefined;
        sync();
      }
    }
    if (token === generation && ack === connection()) await resume?.();
  }

  async function save(ops: MCPOperation[], focus?: string, probe = false) {
    if (!active || busy || verify || !owner) return;
    const ack = owner;
    const token = generation;
    const current = () => active && token === generation && ack === connection();
    if (!current()) return freeze(changed);
    busy = "writing";
    sync();
    notice(t("正在保存…", "Saving…"));
    let savedRevision: string;
    try {
      const receipt = await config_apply({ ack, current, params: { expected_revision: view.saved_revision, ops } });
      savedRevision = receipt.saved_revision;
    } catch (error) {
      const problem = (error ?? {}) as BridgeError;
      if (!current()) return freeze(changed);
      if (problem.code === "config_conflict" || problem.code === "instance_changed") return freeze(conflict);
      if (!["config_invalid", "credential_invalid", "write_not_submitted", "unsupported_command", "config_in_use"].includes(problem.code)) {
        const id = problem.request_id && /^[a-f0-9]{32}$/.test(problem.request_id) ? " · " + problem.request_id : "";
        return freeze(t("保存结果未知，请勿重复提交。重新读取后核对服务配置。", "Save outcome unknown. Reload and check the server before making further changes.") + id);
      }
      busy = undefined;
      sync();
      notice(t("未保存。请检查连接、传输配置、变量名和 glob 规则。", "Not saved. Check the connection, transport, variable names and glob patterns."), true);
      return;
    }
    if (!current()) return freeze(t("原连接已确认保存，请核对当前配置。", "Saved on the previous connection. Review the current settings."));
    busy = undefined;
    selected = focus;
    onSaved?.();
    await load(savedRevision, probe && focus ? { project, server: focus } : undefined);
  }

  function render(adding = false) {
    const config = view.mcp!;
    const ids = Object.keys(config.servers).sort();
    if (adding) selected = undefined;
    else if (!selected || !Object.hasOwn(config.servers, selected)) selected = ids[0];
    const id = selected;
    const saved = id ? config.servers[id] : undefined;
    dirty = false;
    const switchAll = button(config.enabled ? t("停用全部", "Disable MCP") : t("启用 MCP", "Enable MCP"),
      () => void save([{ op: "set_mcp", fields: { enabled: !config.enabled } }], id));
    const global = element("div", "", "mcp-line mcp-global");
    const summary = element("div");
    summary.append(element("strong", config.enabled ? t("MCP 已启用", "MCP enabled") : t("MCP 已停用", "MCP disabled")),
      element("small", t("停用后不加载服务凭据。配置修改在后续轮次生效。", "Disabled servers skip credentials. Changes apply to subsequent turns.")));
    if (view.permission_rules) {
      const rules = element("small", t("已保存的权限规则 · ", "Saved permission rules · ") + permissionSummary(view.permission_rules));
      rules.title = view.permission_rules.sha256;
      summary.append(rules);
    }
    global.append(summary, switchAll);

    const layout = element("div", "", "mcp-layout");
    const list = element("div", "", "mcp-list");
    const add = button(t("添加服务", "Add server"), () => { render(true); notice(""); });
    list.append(add);
    for (const key of ids) {
      const s = config.servers[key];
      const pick = button("", () => {
        selected = key;
        render();
        notice("");
      }, "quiet");
      pick.append(element("strong", key), element("small", (s.type || "—") + " · " +
        (!s.enabled ? t("已停用", "Disabled") : config.enabled ? t("已启用", "Enabled") : t("全局停用", "MCP disabled"))));
      if (key === id) pick.setAttribute("aria-current", "true");
      list.append(pick);
    }
    const editor = element("div", "", "mcp-editor");
    layout.append(list, editor);
    body.replaceChildren(global, layout);
    if (!saved && !adding) {
      editor.append(element("p", t("暂无服务。添加本地命令或远程地址，保存后可探测工具。",
        "No servers yet. Add a local command or remote endpoint, then save to probe its tools.")));
      sync();
      return;
    }

    const name = input(id, "my_server");
    name.readOnly = !!id;
    const enabled = toggle(t("启用此服务", "Enable this server"), saved?.enabled ?? true);
    const transport = element("select");
    for (const [kind, label] of Object.entries(transports)) {
      if (saved?.type && (kind === "stdio") !== (saved.type === "stdio")) continue;
      transport.add(new Option(label, kind));
    }
    transport.value = saved?.type || "stdio";
    const top = element("div", "", "mcp-pair");
    top.append(field(t("服务 ID", "Server ID"), name), field(t("传输方式", "Transport"), transport));
    const originalCommand = saved?.command ?? "";
    const command = input(originalCommand, "npx");
    const selectedCommand = () => command.value === originalCommand ? originalCommand : command.value.trim();
    const args = element("textarea");
    args.placeholder = '["--option", "value"]';
    args.rows = 2;
    args.spellcheck = false;
    const argsLabel = field(t("启动参数 · JSON 字符串数组", "Arguments · JSON string array"), args);
    const replace = toggle(t("替换已保存的参数 ••••", "Replace saved arguments ••••"), false);
    replace.row.hidden = !saved?.args_set;
    argsLabel.hidden = !!saved?.args_set;
    replace.control.onchange = () => { argsLabel.hidden = !replace.control.checked; };
    const local = element("div", "", "mcp-section");
    const commandWarning = element("small", t("启动命令已改变，保存时会清除旧参数和环境变量。请为新程序重新指定。",
      "Changing the command clears saved arguments and environment variables. Set them again for the new program."), "mcp-warning");
    commandWarning.hidden = true;
    let env = credentials(true, saved?.env, markDraft);
    let envCommand = originalCommand;
    local.append(field(t("启动命令", "Command"), command), commandWarning, replace.row, argsLabel, env.root);
    command.oninput = () => {
      const program = selectedCommand();
      if (!saved || program === envCommand) return;
      envCommand = program;
      const different = program !== originalCommand;
      commandWarning.hidden = !different;
      args.value = "";
      replace.control.checked = different;
      replace.row.hidden = different || !saved.args_set;
      argsLabel.hidden = !different && !!saved.args_set;
      const next = credentials(true, different ? {} : saved.env, markDraft);
      env.root.replaceWith(next.root);
      env = next;
    };

    const remote = element("div", "", "mcp-section");
    const originalAddress = saved?.url_redacted ? "" : saved?.url ?? "";
    const url = input(originalAddress, saved?.url_redacted ? (saved.url ?? "") + " · ••••" : "https://example.org/mcp");
    const hint = element("small", saved?.url_redacted
      ? t("已隐藏地址中的敏感内容。留空保留原地址。", "Private address hidden. Leave blank to retain the original.")
      : t("请通过请求头提供凭据。", "Supply credentials through request headers."));
    const warning = element("small", t("地址已改变，保存时会清除旧请求头。请为新地址重新指定凭据。",
      "Changing the address clears old headers when saved. Set fresh credentials for this endpoint."), "mcp-warning");
    warning.hidden = true;
    let headers = credentials(false, saved?.headers, markDraft);
    let headerAddress = originalAddress;
    remote.append(field(t("远程地址", "Endpoint URL"), url), hint, warning, headers.root);
    url.oninput = () => {
      const address = url.value.trim();
      if (address === headerAddress) return;
      headerAddress = address;
      const different = address !== originalAddress;
      warning.hidden = !different || !saved;
      const next = credentials(false, different ? {} : saved?.headers, markDraft);
      headers.root.replaceWith(next.root);
      headers = next;
    };
    function chooseTransport() {
      local.hidden = transport.value !== "stdio";
      remote.hidden = !local.hidden;
    }
    transport.onchange = chooseTransport;
    chooseTransport();

    const filters = element("div", "", "mcp-section");
    filters.append(element("strong", t("工具过滤", "Tool filters")),
      element("small", t("每行一个区分大小写的 glob。允许列表留空表示全部允许，禁用规则优先。",
        "One case-sensitive glob per line. An empty allowlist permits all tools. Deny takes precedence.")));
    const patterns = element("div", "", "mcp-pair");
    function rules(title: string, examples: string, initial?: string[]) {
      const control = element("textarea");
      control.rows = 3;
      control.spellcheck = false;
      control.placeholder = examples;
      control.value = initial?.join("\n") ?? "";
      patterns.append(field(title, control));
      return () => control.value.split("\n").map(line => line.trim()).filter(Boolean);
    }
    const allow = rules(t("允许", "Allow"), "read_*\nlist_*", saved?.allow_tools);
    const deny = rules(t("禁用", "Deny"), "*_private", saved?.deny_tools);
    filters.append(patterns);
    const saveButton = button(t("保存更改", "Save changes"), () => submit(), "primary");
    const resume = button(t("保存并继续探测", "Save and probe tools"), () => submit(true));
    const discard = button(t("放弃更改", "Discard changes"), () => { render(); notice(""); }, "quiet");
    const remove = button(t("删除服务", "Delete server"), () => {
      confirm.hidden = false;
      confirmDelete.focus();
    }, "danger-outline");
    const confirm = element("div", "", "mcp-line mcp-warning");
    const confirmDelete = button(t("确认删除", "Confirm deletion"), () => void save([{ op: "delete_mcp_server", server_id: id! }]), "danger");
    confirm.append(element("span", t(`删除服务 ${id} 及其配置？`, `Delete ${id} and its settings?`)),
      button(t("取消", "Cancel"), () => { confirm.hidden = true; remove.focus(); }), confirmDelete);
    const actions = element("div", "", "mcp-line mcp-actions");
    actions.append(saveButton, discard, remove);
    const output = element("div");
    output.setAttribute("aria-live", "polite");
    const probe = button(t("探测工具", "Probe tools"), () => void runProbe());
    const preview = element("div", "", "mcp-section");
    preview.hidden = !saved;
    const target = element("small", !supportsMethod(owner, "mcp_probe")
      ? t("当前连接不支持探测。", "Probing is unavailable on this connection.")
      : !project ? t("请先选择工作区。", "Select a workspace first.")
      : !config.enabled || !saved?.enabled ? probeFailure.disabled
      : t(`在 ${project} 启动或连接已保存的服务，仅列举工具。`,
        `Start or connect to the saved server in ${project} and list its tools only.`));
    preview.append(target, probe, resume, output);
    editor.append(top, enabled.row, local, remote, filters, actions, confirm, preview);
    editor.oninput = markDraft;
    editor.onchange = markDraft;

    function refreshActions() {
      switchAll.disabled = dirty;
      for (const item of Array.from(list.querySelectorAll("button"))) item.disabled = dirty;
      saveButton.disabled = !dirty;
      discard.hidden = !dirty && !adding;
      remove.hidden = !id || dirty;
      confirm.hidden = true;
      resume.hidden = !dirty || !project || !config.enabled || !enabled.control.checked || !supportsMethod(owner, "mcp_probe");
      probe.disabled = dirty || !project || !config.enabled || !saved?.enabled || !supportsMethod(owner, "mcp_probe");
      sync();
    }
    function markDraft() {
      if (dirty) return refreshActions();
      dirty = true;
      output.replaceChildren();
      notice(t("未保存的更改会暂停切换和探测。保存或放弃后可以继续。", "Save or discard your changes to switch servers or probe tools."));
      refreshActions();
    }
    function submit(probe = false) {
      const server_id = name.value.trim();
      if (!/^[A-Za-z0-9_-]+$/.test(server_id) || !id && Object.hasOwn(config.servers, server_id)) {
        name.focus();
        return notice(t("请使用唯一的服务 ID，仅含字母、数字、下划线和连字符。", "Use a unique ID with letters, numbers, underscores and hyphens."), true);
      }
      const fields: MCPServerFields = { type: transport.value as MCPTransport, enabled: enabled.control.checked,
        allow_tools: allow(), deny_tools: deny() };
      const refs = fields.type === "stdio" ? env.read() : headers.read();
      if (!refs) return notice(t("请检查变量名、请求头名称和重复项。", "Check variable names, header names and duplicates."), true);
      if (fields.type === "stdio") {
        if (!command.value.trim()) {
          command.focus();
          return notice(t("请输入启动命令。", "Enter a command."), true);
        }
        fields.command = selectedCommand();
        const different = saved && fields.command !== originalCommand;
        if (different || Object.keys(refs).length) fields.env = refs;
        if (different || !saved?.args_set || replace.control.checked) {
          let parsed: unknown;
          try { parsed = JSON.parse(args.value.trim() || "[]"); } catch { parsed = null; }
          if (!Array.isArray(parsed) || parsed.some(value => typeof value !== "string" || value.includes("\0"))) {
            args.focus();
            return notice(t("启动参数须为 JSON 字符串数组。", "Enter arguments as a JSON array of strings."), true);
          }
          fields.args = parsed;
        }
      } else {
        const address = url.value.trim();
        if (!saved || address !== originalAddress) {
          if (!validBaseURL(address)) {
            url.focus();
            return notice(t("请输入不含用户信息、查询参数和片段的 HTTP(S) 地址。", "Enter an HTTP(S) URL without user info, query or fragment."), true);
          }
          fields.url = address;
          fields.headers = refs;
        } else if (Object.keys(refs).length) fields.headers = refs;
      }
      void save([{ op: "put_mcp_server", server_id, fields }], server_id, probe);
    }
    async function runProbe() {
      if (!active || busy || verify || dirty || !owner || !id || probe.disabled) return;
      const ack = owner;
      const token = generation;
      const path = project;
      const current = () => active && token === generation && ack === connection() && workspace() === path;
      if (!current()) return update();
      busy = "probing";
      sync();
      notice(t("正在握手并获取工具目录…", "Connecting and listing tools…"));
      output.replaceChildren();
      try {
        const result = await mcp_probe({ ack, current, params: { server_id: id, workspace: path, expected_revision: view.saved_revision } });
        if (!current()) return;
        output.append(toolList(result));
        notice("");
      } catch (error) {
        if (!current()) return;
        const code = (error as BridgeError | null)?.code;
        if (code === "config_conflict") return freeze(conflict);
        notice(code === "deadline_exceeded" ? t("探测超时。", "Probe timed out.")
          : code === "invalid_workspace" ? t("工作区无效。", "Invalid workspace.")
          : code === "inspection_busy" ? t("探测正在进行，请稍后再试。", "A probe is already running. Try again later.")
          : probeFailure.failed, true);
      } finally {
        if (token === generation) {
          busy = undefined;
          sync();
          if (!current()) update();
        }
      }
    }
    refreshActions();
    if (adding) name.focus();
    return runProbe;
  }

  function update() {
    if (!active || busy === "writing" || verify) return;
    if (connection() !== owner) {
      if (dirty) return freeze(changed);
      void load();
    } else if (project !== workspace() && !dirty) {
      void load();
    }
  }

  function close() {
    if (busy === "writing") return false;
    if (dirty && !verify) {
      notice(t("请先保存或放弃更改。", "Save or discard your changes first."), true);
      return false;
    }
    active = false;
    ++generation;
    busy = undefined;
    dirty = false;
    body.replaceChildren();
    return true;
  }

  return {
    open() {
      if (active) return update();
      active = true;
      if (verify) return freeze(verify);
      void load();
    },
    update, close,
    writing: () => busy === "writing",
    dirty: () => dirty,
  };
}
