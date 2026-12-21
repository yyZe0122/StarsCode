import { supportsMethod } from "./protocol-helpers";
import { canManageMCP, config_apply, config_get, mcp_probe } from "./bridge";
import { validBaseURL } from "./first-setup";
import { t } from "./i18n";
import { configEdit, sensitiveText } from "./settings-draft";
import { completedConflict, editReceipt, readConfigReceipt, type ConfigCheck } from "./edit-receipt";
import type { Edit, EditContext } from "./edit-queue";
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

  function read(focus: boolean) {
    const values: Record<string, CredentialRef> = Object.create(null);
    for (const name of removed) values[name] = "";
    const seen = new Set<string>();
    for (const { name, key, existing } of edits.values()) {
      const id = name.value.trim();
      const ref = key.value.trim();
      const normalized = local ? id : id.toLowerCase();
      if (!(local ? /^[A-Za-z_][A-Za-z0-9_]*$/ : /^[!#$%&'*+.^_`|~0-9A-Za-z-]+$/).test(id) || seen.has(normalized)) {
        if (focus) name.focus();
        return undefined;
      }
      seen.add(normalized);
      if (existing && !ref) continue;
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(ref)) {
        if (focus) key.focus();
        return undefined;
      }
      values[id] = `{env:${ref}}`;
    }
    return values;
  }
  function snapshot() {
    return { removed: [...removed], rows: [...edits.values()].filter(row => !row.existing || row.key.value)
      .map(row => ({ name: row.name.value, key: row.key.value, existing: row.existing })) };
  }
  function restore(data: ReturnType<typeof snapshot>) {
    for (const [row, item] of edits) if (data.removed.includes(item.name.value)) {
      row.remove();
      edits.delete(row);
      removed.add(item.name.value);
    }
    for (const item of data.rows) {
      if (!item.existing) add(item.name);
      const row = [...edits.values()].find(row => row.name.value === item.name && row.existing === item.existing);
      if (row) row.key.value = item.key;
    }
  }
  return { root, read, snapshot, restore };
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
  const reload = button(t("重新读取", "Reload"), () => {
    const handle = edit;
    const draft = handle?.read();
    const key = draft?.receipt;
    if (!handle || !key) return void load();
    handle.verify(async ctx => {
      const result = await editReceipt(key);
      const latest = result?.config && draft.config && await readConfigReceipt(result.config, draft.config);
      if (result?.error) ctx.fail(conflict);
      else if (latest === "conflict") ctx.fail(completedConflict);
      else if (latest) ctx.applied(latest.saved_revision);
      else return ctx.unknown(unknown);
      if (active && handle === edit) {
        await load();
        if (active && latest === "conflict") notice(completedConflict, true);
      }
    });
  });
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
  const unknown = t("写入结果待核实，请核对原回执。", "Outcome unknown. Check the original receipt.");
  type Draft = { id: string; enabled: boolean; transport: string; allow: string; deny: string;
    command?: string; args?: string; replace?: boolean; url?: string; refs?: ReturnType<ReturnType<typeof credentials>["snapshot"]>;
    missing?: string[] };
  let edit: Edit<Draft> | undefined;

  function notice(text: string, warning = false) {
    status.textContent = text;
    status.classList.toggle("mcp-warning", warning);
  }

  function sync() {
    body.disabled = !!busy || !!verify;
    reload.disabled = !!busy;
    reload.textContent = verify ? t("重新读取并核对", "Reload to verify") : t("重新读取", "Reload");
  }

  function freeze(reason: string) {
    verify = reason;
    busy = undefined;
    notice(reason, true);
    sync();
  }

  async function load(savedRevision?: string) {
    if (!active || busy === "writing") return;
    edit?.pause(t("草稿已保留。", "Draft retained."));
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
      render();
      if (savedRevision && savedRevision !== next.saved_revision) {
        notice(t("保存后配置又有变化。请核对当前内容。", "Settings changed after saving. Review the current values."), true);
      } else if (!dirty && !verify) notice(savedRevision ? t("已生效。", "Applied.") : "");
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
  }

  async function save(ops: MCPOperation[], ctx: EditContext, handle: Edit<Draft>, focus?: string) {
    if (!active || busy || verify || !owner || handle !== edit || view.saved_revision !== ctx.base) return ctx.fail(changed);
    const ack = owner;
    const token = generation;
    const current = () => active && token === generation && ack === connection() && workspace() === project && handle === edit;
    if (!current()) return ctx.fail(changed);
    busy = "writing";
    sync();
    notice(t("正在写入…", "Writing…"));
    let savedRevision: string;
    try {
      const op = ops[0];
      const check: ConfigCheck = { file: view.active_file, mcp: true,
        ...(op.op !== "set_mcp" && { server: op.server_id }),
        ...(op.op === "delete_mcp_server" ? { absent: true } : { enabled: op.fields.enabled! }) };
      const receipt = await config_apply({ ack, current: () => current() && ctx.current() && canManageMCP(ack),
        remember: params => ctx.remember(params, check), params: { expected_revision: ctx.base, ops } });
      savedRevision = receipt.saved_revision;
      const currentView = await readConfigReceipt(receipt, check);
      if (!currentView) throw { code: "run_unresolved" };
      if (currentView === "conflict") {
        ctx.fail(completedConflict);
        return freeze(completedConflict);
      }
    } catch (error) {
      const problem = (error ?? {}) as BridgeError;
      const uncertain = !!handle.read()?.receipt && (!problem.code || ["run_unresolved", "invalid_result", "storage_error", "protocol_error"].includes(problem.code));
      const reason = uncertain ? unknown : problem.code === "config_conflict" ? conflict
        : t("未生效。请检查连接、传输方式、变量名和工具过滤规则。", "Check the connection, transport, variable names and tool filters.");
      if (uncertain) ctx.unknown(reason);
      else ctx.fail(reason);
      busy = undefined;
      if (uncertain) return freeze(reason);
      notice(reason, true);
      sync();
      return;
    }
    ctx.applied(savedRevision);
    busy = undefined;
    if (!current()) return freeze(changed);
    selected = focus;
    onSaved?.();
    await load(savedRevision);
  }

  function render(adding = false) {
    edit?.pause(t("草稿已保留。", "Draft retained."));
    const config = view.mcp!;
    const ids = Object.keys(config.servers).sort();
    if (adding) selected = undefined;
    else if (!selected || !Object.hasOwn(config.servers, selected)) selected = ids[0];
    const id = selected;
    const saved = id ? config.servers[id] : undefined;
    dirty = false;
    const handle = edit = configEdit<Draft>(owner!, project, view, "mcp", id ?? (adding ? "+new" : "+all"));
    function action(ops: MCPOperation[], focus?: string) {
      if (busy || handle !== edit || handle.blocked()) return notice(unknown, true);
      const op = ops[0];
      const key = op.op === "set_mcp" ? "+all" : op.server_id;
      const operation = configEdit<Draft>(owner!, project, view, "mcp-action", key);
      const raw: Draft = { id: key, enabled: config.enabled, allow: "", deny: "", transport: "" };
      operation.change(raw, {}, { immediate: true, run: async ctx => {
        if (handle !== edit || !active) return ctx.fail(changed);
        edit = operation;
        await save(ops, ctx, operation, focus);
        if (edit === operation && !operation.read()?.receipt) edit = handle;
      } });
    }
    const switchAll = button(config.enabled ? t("停用全部", "Disable MCP") : t("确认启用 MCP", "Confirm enabling MCP"),
      () => action([{ op: "set_mcp", fields: { enabled: !config.enabled } }], id));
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
    const add = button(t("添加服务", "Add server"), () => { notice(""); render(true); });
    list.append(add);
    for (const key of ids) {
      const s = config.servers[key];
      const pick = button("", () => {
        selected = key;
        notice("");
        render();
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
      editor.append(element("p", t("暂无服务。添加本地命令或远程地址，创建后可探测工具。",
        "No servers yet. Add a local command or remote endpoint, then create it to probe its tools.")));
      sync();
      return;
    }

    const name = input(id, "my_server");
    name.readOnly = !!id;
    const enabled = toggle(t("启用此服务", "Enable this server"), saved?.enabled ?? true);
    enabled.control.setAttribute("role", "switch");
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
      if (program === envCommand) return;
      envCommand = program;
      const different = program !== originalCommand;
      commandWarning.hidden = !different;
      args.value = "";
      replace.control.checked = different;
      replace.row.hidden = different || !saved?.args_set;
      argsLabel.hidden = !different && !!saved?.args_set;
      const next = credentials(true, different ? {} : saved?.env, markDraft);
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
      return control;
    }
    const allow = rules(t("允许", "Allow"), "read_*\nlist_*", saved?.allow_tools);
    const deny = rules(t("禁用", "Deny"), "*_private", saved?.deny_tools);
    filters.append(patterns);
    const create = button(t("确认创建服务", "Confirm and create server"), () => markDraft(undefined, true), "primary");
    const approve = button(t("确认更改", "Confirm changes"), () => markDraft(undefined, true), "warning");
    approve.hidden = true;
    create.hidden = !adding;
    const discard = button(t("放弃更改", "Discard changes"), () => {
      if (handle.discard()) { notice(""); render(); }
    }, "quiet");
    const remove = button(t("删除服务", "Delete server"), () => {
      confirm.hidden = false;
      confirmDelete.focus();
    }, "danger-outline");
    const confirm = element("div", "", "mcp-line mcp-warning");
    const confirmDelete = button(t("确认删除", "Confirm deletion"), () => action([{ op: "delete_mcp_server", server_id: id! }]), "danger");
    confirm.append(element("span", t(`删除服务 ${id} 及其配置？`, `Delete ${id} and its settings?`)),
      button(t("取消", "Cancel"), () => { confirm.hidden = true; remove.focus(); }), confirmDelete);
    const actions = element("div", "", "mcp-line mcp-actions");
    actions.append(create, approve, discard, remove);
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
    preview.append(target, probe, output);
    editor.append(top, enabled.row, local, remote, filters, actions, confirm, preview);
    editor.oninput = markDraft;
    editor.addEventListener("compositionend", event => markDraft(event));
    editor.addEventListener("focusout", event => {
      if (event.relatedTarget !== discard) handle.flush();
    });

    function refreshActions() {
      switchAll.disabled = dirty;
      create.disabled = !dirty;
      discard.hidden = !dirty && !adding;
      remove.hidden = !id || dirty;
      confirm.hidden = true;
      probe.disabled = dirty || !project || !config.enabled || !saved?.enabled || !supportsMethod(owner, "mcp_probe");
      sync();
    }
    const previous = handle.read();
    const incomplete = new Set(previous?.raw.missing ?? []);
    if (previous) {
      const raw = previous.raw;
      if (!id) name.value = raw.id ?? "";
      if (raw.transport in transports) transport.value = raw.transport;
      enabled.control.checked = raw.enabled ?? enabled.control.checked;
      chooseTransport();
      if (raw.command !== undefined) {
        command.value = raw.command;
        command.oninput?.(new Event("input"));
      }
      if (raw.url !== undefined) {
        url.value = raw.url;
        url.oninput?.(new Event("input"));
      }
      args.value = raw.args ?? "";
      replace.control.checked = !!raw.replace;
      argsLabel.hidden = !!saved?.args_set && !replace.control.checked;
      if (raw.refs) (local.hidden ? headers : env).restore(raw.refs);
      allow.value = raw.allow ?? allow.value;
      deny.value = raw.deny ?? deny.value;
      dirty = true;
      notice(previous.receipt ? unknown : previous.base !== view.saved_revision ? conflict :
        incomplete.size ? missingNotice() : previous.reason, true);
    }
    function missingNotice() {
      return t("仅原窗口保留的字段，请重新填写：", "Re-enter fields kept only in the previous window: ") + [...incomplete].join(", ");
    }
    function markDraft(event?: Event, approved = false) {
      if (busy || edit !== handle || !active || verify) return;
      dirty = true;
      output.replaceChildren();
      approve.hidden = true;
      const source = event?.target;
      if (source === transport) chooseTransport();
      const refs = local.hidden ? headers : env;
      for (const [key, control] of Object.entries({ id: name, command, args, url, allow, deny, refs: refs.root })) {
        if (source && (source === control || control.contains(source as Node))) incomplete.delete(key);
      }
      const rows = refs.snapshot();
      const raw: Draft = { id: name.value, transport: transport.value, enabled: enabled.control.checked,
        allow: allow.value, deny: deny.value, command: command.value, args: args.value,
        replace: replace.control.checked, url: url.value, refs: rows };
      const safe: Partial<Draft> = { enabled: raw.enabled, transport: raw.transport };
      const missing = new Set(incomplete);
      if (!local.hidden && (command.value !== originalCommand || !saved)) missing.add("command");
      if (!local.hidden && (replace.control.checked || args.value)) missing.add("args");
      if (local.hidden && (url.value !== originalAddress || !saved)) missing.add("url");
      if (rows.removed.length || rows.rows.length) missing.add("refs");
      for (const key of ["id", "allow", "deny"] as const) {
        if (sensitiveText(raw[key])) missing.add(key);
        else safe[key] = raw[key];
      }
      if (missing.size) safe.missing = [...missing];
      if (incomplete.size) raw.missing = [...incomplete];
      if (saved && !incomplete.size && !rows.rows.length && !rows.removed.length && !replace.control.checked && !args.value
        && enabled.control.checked === saved.enabled && transport.value === saved.type
        && command.value === originalCommand && url.value === originalAddress
        && allow.value === (saved.allow_tools ?? []).join("\n") && deny.value === (saved.deny_tools ?? []).join("\n")
        && handle.discard()) {
        dirty = false;
        notice("");
        return refreshActions();
      }
      const composing = (event as InputEvent)?.isComposing;
      const ops = composing || incomplete.size ? undefined : validate(approved);
      const reason = incomplete.size ? missingNotice() : composing ? t("输入中…", "Composing…") : !ops ? status.textContent! : undefined;
      handle.change(raw, safe, { missing: !!missing.size, ...(reason && { reason }),
        immediate: approved || source === transport || source === enabled.control || source === replace.control,
        ...(ops && { run: (ctx: EditContext) => save(ops, ctx, handle, raw.id.trim()) }) });
      const retained = handle.read();
      if (!busy && retained) notice(retained.base !== view.saved_revision ? conflict : retained.reason, !!reason || !!handle.problem());
      refreshActions();
    }
    function validate(approved: boolean): MCPOperation[] | undefined {
      const list = (field: HTMLTextAreaElement) => field.value.split(/\r?\n/).map(s => s.trim()).filter(Boolean);
      const invalid = (reason: string) => { notice(reason, true); return undefined; };
      if (!Object.hasOwn(transports, transport.value)) return invalid(t("请选择传输方式。", "Choose a transport."));
      const server_id = name.value.trim();
      if (!/^[A-Za-z0-9_-]+$/.test(server_id) || !id && Object.hasOwn(config.servers, server_id)) {
        return invalid(t("请使用唯一的服务 ID，仅含字母、数字、下划线和连字符。", "Use a unique ID with letters, numbers, underscores and hyphens."));
      }
      const fields: MCPServerFields = { type: transport.value as MCPTransport, enabled: enabled.control.checked,
        allow_tools: list(allow), deny_tools: list(deny) };
      // path.Match accepts escaped literals and character classes with optional ranges.
      const glob = /^(?:\\.|[^\\[]|\[\^?(?:(?:\\.|[^\]\\-])(?:-(?:\\.|[^\]\\-]))?)+\])+$/u;
      if ([...fields.allow_tools!, ...fields.deny_tools!].some(pattern => pattern.includes("\0") || !glob.test(pattern))) {
        return invalid(t("请检查允许或禁用列表中的通配符。", "Check glob patterns in the allow and deny lists."));
      }
      const refs = fields.type === "stdio" ? env.read(approved) : headers.read(approved);
      if (!refs) return invalid(t("请检查变量名、请求头名称和重复项。", "Check variable names, header names and duplicates."));
      if (fields.type === "stdio") {
        if (!command.value.trim() || command.value.includes("\0")) {
          return invalid(t("请输入启动命令。", "Enter a command."));
        }
        fields.command = selectedCommand();
        const different = saved && fields.command !== originalCommand;
        if (different || Object.keys(refs).length) fields.env = refs;
        if (different || !saved?.args_set || replace.control.checked) {
          let parsed: unknown;
          try { parsed = JSON.parse(args.value.trim() || "[]"); } catch { parsed = null; }
          if (!Array.isArray(parsed) || parsed.some(value => typeof value !== "string" || value.includes("\0"))) {
            return invalid(t("启动参数须为 JSON 字符串数组。", "Enter arguments as a JSON array of strings."));
          }
          fields.args = parsed;
        }
      } else {
        const address = url.value.trim();
        if (!saved || address !== originalAddress) {
          if (!validBaseURL(address)) {
            return invalid(t("请输入不含用户信息、查询参数和片段的 HTTP(S) 地址。", "Enter an HTTP(S) URL without user info, query or fragment."));
          }
          fields.url = address;
          fields.headers = refs;
        } else if (Object.keys(refs).length) fields.headers = refs;
      }
      const needsApproval = !saved || fields.enabled && !saved.enabled || fields.type !== saved.type
        || fields.command !== saved.command && fields.type === "stdio" || fields.url !== undefined
        || replace.control.checked || !!fields.args?.length || Object.keys(refs).length > 0
        || !!saved.allow_tools?.length && (!fields.allow_tools!.length || fields.allow_tools!.some(rule => !saved.allow_tools!.includes(rule)))
        || !!saved.deny_tools?.some(rule => !fields.deny_tools!.includes(rule));
      if (needsApproval && !approved) {
        approve.hidden = adding;
        return invalid(t("请核对服务目标、参数、凭据引用及工具范围。更改会影响所有使用此服务的项目。",
          "Review the endpoint, arguments, credential references and tool access for all projects using this server.")
          + " · " + server_id + " · " + view.saved_revision.slice(0, 10));
      }
      return [{ op: "put_mcp_server", server_id, fields }];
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
    if (active && busy !== "writing" && (connection() !== owner || project !== workspace())) void load();
  }

  function close() {
    if (busy === "writing") return false;
    edit?.pause(t("草稿已保留。", "Draft retained."));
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
      verify = "";
      void load();
    },
    update, close,
    writing: () => busy === "writing",
    dirty: () => dirty,
  };
}
