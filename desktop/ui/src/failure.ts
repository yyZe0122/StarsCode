import { t } from "./i18n";
import { iconButton } from "./star-icons";
import { bindContextMenu, controlItem, disclosureItem } from "./context-menu";
import { codexModelCheck, codexModelFailureReport, inspectionErrorCodes } from "./inspection-types";
import { element } from "./turn";
import { runtimeReasons, type BridgeError, type Failure, type FailureCategory } from "./types";
import "./failure.css";

const local = t("本地配置与环境", "Local setup");
const network = t("网络与代理", "Network & proxy");
const cloud = t("云端与协议", "Service & protocol");
type Action = "providers" | "diagnostics" | "reconnect";

const modelCheckMessages: Record<NonNullable<Failure["check"]>, string> = {
  version_probe: t("无法核实 Codex 的版本探测结果", "Could not verify the Codex version probe response"),
  initialize: t("Codex 握手响应未通过校验", "The Codex handshake response failed validation"),
  initialize_rpc: t("Codex 握手时收到无效的 RPC 消息", "Received an invalid RPC message during the Codex handshake"),
  initialize_response: t("Codex 握手结果的结构无效", "The Codex handshake result has an invalid structure"),
  initialize_user_agent: t("无法解析 Codex 握手中的产品名和版本", "Could not read the product name and version from the Codex handshake"),
  initialize_codex_home: t("Codex 握手时无法核实所选账号目录", "Could not verify the selected account directory during the Codex handshake"),
  initialize_exchange: t("Codex 握手收发失败或收到意外请求", "Codex handshake I/O failed or the server sent an unexpected request"),
  config_read: t("Codex 的生效配置未通过只读检查", "The effective Codex configuration failed the read-only check"),
  config_hooks: t("Codex 的 Hooks 配置未通过只读检查，请核对启用状态和事件处理程序",
    "The Codex Hooks configuration failed the read-only check. Review enabled hooks and event handlers"),
  config_requirements: t("Codex 的托管要求未通过检查", "The Codex managed requirements check failed"),
  model_provider: t("Codex 的模型提供方列表未通过校验", "The Codex model provider list failed validation"),
  account_read: t("无法核实 Codex 返回的登录状态", "Could not verify the sign-in status returned by Codex"),
  model_list: t("Codex 的模型列表分页或候选项未通过校验", "Codex model list pagination or model entries failed validation"),
  result_validation: t("Codex 模型查询结果未通过 Core 校验", "Core rejected the Codex model discovery result"),
};

const runtimeMessages: Record<NonNullable<Failure["runtime_reason"]>, string> = {
  tool_interface: t("Codex 动态工具请求格式无效。请核对程序版本和工具接口。", "Invalid Codex dynamic tool request. Check the agent version and tool interface."),
  tool_identity: t("Codex 工具调用与当前轮次或活动工具项不匹配。请核对本轮记录。", "The Codex call did not match this turn or an active tool item. Review the turn history."),
  tool_permission: t("本轮未授权或未注册该工具。请核对工具权限和角色设置。", "The tool was not authorized or registered for this turn. Check tool permissions and role settings."),
  tool_input: t("无法核实工具调用与已声明的输入一致。请核对本轮记录。", "Could not match the tool call to the announced input. Review the turn history."),
  tool_completion: t("工具完成回显未通过校验。请核对执行结果，避免重复操作。", "The tool completion failed validation. Check the outcome before repeating any action."),
  approval: t("审批阶段未能完成核验。请核对本轮请求、目标和应答。", "Could not complete approval checks. Review this turn’s request, target and response."),
  request_duplicate: t("收到重复的交互请求。请核对原请求的处理结果。", "Received a duplicate interaction request. Check the original outcome."),
  request_withdrawn: t("程序撤回了待处理请求。请核对已有操作的实际结果。", "The agent withdrew a pending request. Check the effects of earlier actions."),
  receipt: t("未能确认交互回执。请核对原请求和实际结果，不要重复提交。", "Could not confirm the interaction receipt. Check the original request and its effects. Do not resubmit."),
  workflow_supervision: t("未能生成恒星监督所需的状态页。请在群星进度中核对待处理项。", "Could not prepare the workflow state for the star. Check pending items in workflow progress."),
};

// Keep the clipboard and the summary on the same allowlist, including
// when the failure comes from a live event rather than a history page.
function runtimeReason(f: Failure) {
  if (f.runtime_reason === undefined || f.check !== undefined || f.retryable !== false) return;
  const reason = runtimeReasons.find(r => r === f.runtime_reason);
  if (!reason) return;
  if (f.category === "driver" && f.code === "protocol_invalid" && f.source === "codex" && f.stage === "protocol") {
    if (["tool_interface", "tool_identity", "tool_permission", "tool_input", "tool_completion", "request_duplicate", "receipt"].includes(reason)) return reason;
  } else if (f.category === "unclassified" && f.stage === "turn") {
    if (f.code === "turn_unknown" && f.source === "core" && reason === "workflow_supervision") return reason;
    if (f.code === "driver_unknown") {
      if ((reason === "approval" || reason === "receipt") && ["codex", "claude", "acp"].includes(f.source)) return reason;
      if (reason === "request_withdrawn" && ["codex", "claude"].includes(f.source)) return reason;
      if (reason === "request_duplicate" && f.source === "codex") return reason;
    }
  }
}

const groups: Record<FailureCategory, { label: string; action: Action; messages: Record<string, string> }> = {
  config: { label: local, action: "providers", messages: {
    invalid_json: t("本地配置的 JSON 格式有误", "Invalid JSON in the local configuration"),
    duplicate_key: t("本地配置中有重复的键", "Duplicate key in the local configuration"),
    invalid_fields: t("配置字段或模型绑定无效", "Invalid configuration field or model binding"),
    invalid_env: t("本地环境变量文件格式有误", "Invalid local environment file"),
    credential_missing: t("未找到配置引用的凭据，请核对本地凭据", "Referenced credential missing. Check local credentials"),
    instance_disabled: t("提供方实例已停用", "Provider instance disabled"),
    config_invalid: t("本地配置未通过校验", "Local configuration validation failed"),
    config_fallback: t("Codex 报告配置加载失败并改用默认设置，StarsCode 已停止本次操作。请检查 Codex 配置和托管策略",
      "Codex reported a fallback to defaults after a configuration error. StarsCode stopped this operation. Check the Codex configuration and managed policies"),
    config_policy_conflict: t("Codex 的生效配置与本次连接要求不一致。请核对登录存储、服务商和权限设置",
      "The effective Codex configuration conflicts with this connection. Check credential storage, provider and permission settings"),
    config_unverified: t("无法核实 Codex 的关键配置是否生效，StarsCode 已停止本次操作。请检查 Codex 版本和策略设置",
      "StarsCode could not verify the effective Codex settings and stopped this operation. Check the Codex version and policies"),
  } },
  executable: { label: local, action: "providers", messages: {
    installation_busy: t("本地安装正在使用中", "Local installation in use"),
    update_timeout: t("程序更新超时，请核实已安装版本", "Update timed out. Verify the installed version"),
    update_cancelled: t("程序更新已取消，请核实已安装版本", "Update cancelled. Verify the installed version"),
    executable_missing: t("找不到本地程序，请核对程序路径", "Local program missing. Check its path"),
    executable_unsafe: t("本地程序未通过安全检查", "Local program failed security checks"),
    executable_unavailable: t("无法使用本地程序，请核对路径和权限", "Local program unavailable. Check its path and permissions"),
  } },
  version: { label: local, action: "providers", messages: {
    update_plan_invalid: t("更新计划已失效，请重新检查版本", "Update plan no longer valid. Check versions again"),
    installation_changed: t("本地安装已变化，请重新检查版本", "Local installation changed. Check versions again"),
    update_unverified: t("无法核实更新后的程序版本", "Could not verify the program version after the update"),
    version_mismatch: t("本地程序版本不兼容", "Incompatible local program version"),
    digest_mismatch: t("未能核实本地程序来源或 CLI 身份", "Couldn’t verify the local program’s origin or CLI identity"),
  } },
  runtime_directory: { label: local, action: "diagnostics", messages: {
    runtime_directory_error: t("运行目录不可用，请检查目录权限", "Runtime directory unavailable. Check directory permissions"),
  } },
  network: { label: network, action: "diagnostics", messages: {
    dns: t("DNS 域名解析失败", "DNS lookup failed"),
    connection_refused: t("目标拒绝连接，请核对地址和端口", "Connection refused. Check the address and port"),
    tls: t("TLS 安全连接失败，请核对证书和地址", "TLS connection failed. Check the certificate and address"),
    timeout: t("网络请求超时", "Network request timed out"),
    connection_interrupted: t("网络连接中断", "Network connection interrupted"),
  } },
  proxy: { label: network, action: "diagnostics", messages: {
    proxy_connect: t("无法连接代理，请检查代理设置", "Proxy connection failed. Check the proxy settings"),
    proxy_authentication: t("代理要求认证，请核对代理凭据", "Proxy authentication required. Check the proxy credentials"),
  } },
  authentication: { label: cloud, action: "providers", messages: {
    not_authenticated: t("本地程序未登录，请核对登录状态", "Agent not signed in. Check the sign-in status"),
    rpc_authentication: t("RPC 要求认证，请核对程序登录状态", "RPC authentication required. Check the agent sign-in"),
    http_authentication: t("凭据未通过认证，请核对密钥", "Authentication failed. Check your API key"),
    stream_authentication: t("服务报告认证失败，请核对凭据", "Service authentication failed. Check your credentials"),
  } },
  permission: { label: cloud, action: "providers", messages: {
    permission_denied: t("程序拒绝了所选权限，请核对权限策略", "Agent denied the requested permissions. Check its policy"),
    rpc_permission: t("RPC 调用被拒绝，请检查程序权限", "RPC permission denied. Check agent permissions"),
    http_permission: t("服务拒绝访问，请核对账号和模型权限", "Access denied. Check account and model permissions"),
    stream_permission: t("服务报告权限不足", "The service reported insufficient permissions"),
    admission_denied: t("当前权限不满足任务准入要求", "Current permissions do not allow this task"),
  } },
  rate_limit: { label: cloud, action: "diagnostics", messages: {
    http_rate_limit: t("请求已被限流", "Request rate limited"),
    stream_rate_limit: t("服务在响应流中报告限流", "The service reported a rate limit during streaming"),
  } },
  quota: { label: cloud, action: "providers", messages: {
    http_quota: t("服务确认额度已耗尽，请核对账号用量", "Quota exhausted. Check account usage"),
    stream_quota: t("服务在响应流中报告额度耗尽", "The service reported exhausted quota during streaming"),
  } },
  upstream: { label: cloud, action: "diagnostics", messages: {
    http_upstream: t("云端服务发生故障", "Upstream service error"),
    stream_upstream: t("云端服务在响应中途发生故障", "Upstream service failed during streaming"),
  } },
  invalid_request: { label: cloud, action: "diagnostics", messages: {
    http_invalid_request: t("服务拒绝请求，请核对参数和附件", "Request rejected. Check parameters and attachments"),
    stream_invalid_request: t("服务报告请求无效，请核对参数和附件", "Service reported an invalid request. Check parameters and attachments"),
    invalid_request: t("请求无效，请核对参数和附件", "Invalid request. Check parameters and attachments"),
  } },
  driver: { label: cloud, action: "diagnostics", messages: {
    rpc_rejected: t("程序拒绝了 RPC 请求", "Agent rejected the RPC request"),
    process_exit: t("程序进程意外退出", "Agent process exited unexpectedly"),
    process_start: t("程序进程启动失败", "Agent process failed to start"),
    protocol_invalid: t("程序的协议响应未通过校验", "The agent protocol response failed validation"),
    session_reset: t("Claude Code 已重置会话，原会话绑定失效。请核对会话后再继续",
      "Claude Code reset the session. Check the conversation before continuing"),
    tool_deferred: t("Claude Code 已推迟工具调用，本轮尚未完成。请先核对工具状态",
      "Claude Code deferred a tool call. This turn is incomplete. Check the tool status before continuing"),
    turn_failed: t("程序报告轮次执行失败", "Agent reported a failed turn"),
  } },
  unclassified: { label: cloud, action: "diagnostics", messages: {
    verification_unknown: t("无法核实本地程序", "Could not verify the local program"),
    driver_unknown: t("程序执行失败，原因未确定", "Agent failed for an unknown reason"),
    transport_unknown: t("请求传输失败，原因未确定", "Request transport failed for an unknown reason"),
    http_unknown: t("服务返回异常状态，原因未确定", "Unexpected HTTP response. Cause unknown"),
    stream_unknown: t("响应流失败，原因未确定", "Response stream failed for an unknown reason"),
    response_invalid: t("无法解析服务响应", "Could not parse the service response"),
    command_failed: t("Core 命令失败，原因未确定", "Core command failed for an unknown reason"),
    turn_unknown: t("轮次执行失败，原因未确定", "Turn failed for an unknown reason"),
  } },
};

export function failureOf(error: unknown) {
  return (error as BridgeError | null)?.failure;
}

// A generic command failure adds no evidence to a more specific inspection
// result (including ACP's deadline_exceeded report).
export function inspectionFailure(error: unknown) {
  const failure = failureOf(error);
  if (failure?.code !== "command_failed") return failure;
  const outer = error as BridgeError & { reason?: string; state?: string; local?: { state: string }; upstream?: { reason?: string } };
  const code = outer.code ?? outer.reason ?? outer.upstream?.reason;
  const state = outer.local?.state ?? outer.state ?? "";
  if (code && code !== "command_failed" || ["missing", "unsafe", "unsupported", "signed_out", "unverified", "blocked"].includes(state)) return;
  return failure;
}

export function inspectionIDs(error: unknown): Receipt {
  const { request_id, correlation_id } = (error ?? {}) as BridgeError;
  const rows: Receipt = [];
  if (typeof request_id === "string" && /^[A-Za-z0-9_.:-]{1,64}$/.test(request_id)) {
    rows.push([t("请求 ID", "Request ID"), request_id]);
  } else if (!codexModelFailureReport(error)) return rows;
  if (typeof correlation_id === "string" && /^[0-9a-f]{32}$/.test(correlation_id)) {
    rows.push([t("诊断关联号", "Diagnostic ID"), correlation_id]);
  }
  return rows;
}

// Derive the copyable evidence from the same error as the status text.
// A generic wrapper or a repeated failure code adds no information.
export function inspectionFields(error: unknown): Receipt {
  const rows = inspectionIDs(error);
  const code = (error as BridgeError)?.code;
  if (code !== "command_failed" && code !== failureOf(error)?.code && inspectionErrorCodes.some(allowed => allowed === code)) {
    rows.push([t("检查错误码", "Check error"), code]);
  }
  return rows;
}

export function failureOrigin(f: Failure) {
  if (runtimeReason(f)) return f.source === "core" ? t("工作流监督", "Workflow supervision") : t("轮次交互", "Turn interaction");
  if (f.source === "agentenv" || f.code === "process_start" || f.code === "process_exit") return local;
  if (f.code === "transport_unknown") return network;
  return groups[f.category].label;
}

// Rust validates the category/code pair and the closed set of public fields.
// In particular a Retry-After header alone cannot explain an HTTP 429.
export function failureInfo(f: Failure) {
  const { action, messages } = groups[f.category];
  const label = failureOrigin(f);
  const unknown429 = f.category === "unclassified" && f.code === "http_unknown" && f.http_status === 429;
  const check = codexModelCheck(f);
  const runtime = runtimeReason(f);
  const message = runtime ? runtimeMessages[runtime]
    : check ? modelCheckMessages[check]
    : unknown429 ? t("服务未说明拒绝原因", "The service did not specify the cause")
    : f.source === "agentenv" && f.code === "version_mismatch" ? t("程序版本信息未通过检查", "Program version information failed validation")
    : messages[f.code] ?? t("失败原因未确定", "Cause unknown");
  const wait = f.retry_after_seconds;
  const summary = [f.http_status && `HTTP ${f.http_status}`, message, f.file,
    f.offset !== undefined && t(`第 ${f.offset} 字节`, `Byte ${f.offset}`),
    wait !== undefined && t(`建议等待 ${wait} 秒`, `Suggested wait ${wait} s`)].filter(Boolean).join(" · ");
  const checkProvider = f.category === "network" && ["dns", "connection_refused", "tls"].includes(f.code)
    || !runtime && f.category === "driver" && ["protocol_invalid", "process_start"].includes(f.code)
    || f.category === "unclassified" && f.code === "verification_unknown";
  return { label, summary, action: checkProvider ? "providers" as const : action };
}

// A single allowlist feeds both the receipt and the clipboard. Never serialize
// a bridge error, its detail, or the surrounding provider/editor DOM.
type Receipt = [string, string | number][];
export function receipt(f: Failure): Receipt {
  const rows: Receipt = [];
  function field(name: string, value?: string | number) {
    if (value !== undefined) rows.push([name, value]);
  }
  field(t("来源", "Origin"), failureOrigin(f));
  field(t("类别", "Category"), f.category);
  field(t("细码", "Code"), f.code);
  field(t("阶段", "Stage"), f.stage);
  field(t("检查项", "Check"), codexModelCheck(f));
  field(t("运行原因", "Runtime reason"), runtimeReason(f));
  field(t("来源组件", "Component"), f.source);
  field(t("可重试", "Retryable"), f.retryable ? t("稍后可重试", "Can retry later") : t("否", "No"));
  field(t("HTTP 状态", "HTTP status"), f.http_status);
  field(t("RPC 码", "RPC code"), f.rpc_code);
  field(t("退出码", "Exit code"), f.exit_code);
  field(t("文件", "File"), f.file);
  field(t("字节位置", "Byte offset"), f.offset);
  field(t("建议等待（秒）", "Suggested wait (s)"), f.retry_after_seconds);
  return rows;
}

function grid(rows: Receipt) {
  const fields = element("dl", "", "fields failure-fields");
  for (const [name, value] of rows) fields.append(element("dt", name), element("dd", String(value)));
  return fields;
}

export function failureFields(f: Failure) {
  return grid(receipt(f));
}

const destinations = {
  providers: ["settings-manage", t("模型与连接", "Models & connections")],
  diagnostics: ["settings-diagnostics", t("诊断日志", "Diagnostics")],
  reconnect: ["retry", t("重新连接 Core", "Reconnect Core")],
};

export type Repair = { label: string; run(): void };
type Destination = Action | Repair;

export function executableFailure(f: Failure) {
  return f.category === "executable" || ["digest_mismatch", "version_mismatch", "process_start", "verification_unknown"].includes(f.code);
}

export function credentialFailure(f: Failure) {
  return f.category === "authentication" || f.code === "credential_missing" || f.http_status === 401;
}

export function focusRepairField(field: HTMLElement) {
  if (!field.isConnected || field.matches(":disabled") || field.closest("[inert]")) return;
  const panel = field.closest<HTMLElement>("#setup-form .provider-panel[hidden]");
  if (panel) document.getElementById(panel.getAttribute("aria-labelledby")!)!.click();
  for (let node = field.closest("details"); node; node = node.parentElement?.closest("details") ?? null) node.open = true;
  field.focus({ preventScroll: true });
  field.scrollIntoView({ block: "nearest" });
}

export function programRepair(field: HTMLInputElement) {
  return (f: Failure): Destination => executableFailure(f)
    ? { label: t("定位程序路径", "Locate executable"), run: () => focusRepairField(field) } : "diagnostics";
}

function actionButton(action: Destination, caption?: string) {
  if (action === "providers" && document.getElementById("settings-manage")!.matches(":disabled")) action = "diagnostics";
  const navigation = typeof action === "string" ? destinations[action] : undefined;
  const button = element("button", caption ?? (typeof action === "string" ? destinations[action][1] : action.label),
    navigation ? "quiet failure-action" : "quiet failure-repair");
  button.type = "button";
  button.onclick = event => {
    if (event.detail > 1 || !button.isConnected || button.closest("[inert]")) return;
    if (typeof action !== "string") return action.run();
    // Reuse the navigation owner's draft, write and unresolved-receipt guards.
    const target = document.getElementById(destinations[action][0]) as HTMLButtonElement;
    if (!target.matches(":disabled") && !target.closest("[inert]")) target.click();
  };
  return button;
}

export function diagnosticBlock(summary: string, rows: Receipt, target: Destination, warning = false) {
  const block = element("div", "", "failure-capsule sc-diag-block");
  block.dataset.tone = warning ? "warn" : "error";
  const main = element("div", "", "sc-diag-main");
  const actions = element("div", "", "sc-diag-actions");
  const copyLabel = t("复制摘要", "Copy summary");
  const copy = iconButton(element("button", "", "quiet sc-diag-copy"), "copy", copyLabel);
  copy.type = "button";
  copy.setAttribute("aria-live", "polite");
  copy.onclick = async event => {
    if (event.detail > 1 || copy.hasAttribute("aria-disabled") || block.closest("[inert]")) return;
    copy.setAttribute("aria-disabled", "true");
    try {
      await navigator.clipboard.writeText(rows.map(([key, value]) => key + " = " + value).join("\n"));
      iconButton(copy, "check", t("已复制", "Copied"));
      window.setTimeout(() => {
        iconButton(copy, "copy", copyLabel);
        copy.removeAttribute("aria-disabled");
      }, 1400);
    } catch {
      // WebView may deny clipboard access. The receipt remains selectable.
      copy.removeAttribute("aria-disabled");
    }
  };
  const repair = actionButton(target);
  actions.append(repair, copy);
  main.append(element("span", summary, "failure-summary"), actions);
  const details = element("details", "", "sc-diag-receipt");
  const toggle = element("summary", t("诊断回执", "Diagnostic receipt"));
  toggle.onclick = event => { if (event.detail > 1) event.preventDefault(); };
  details.append(toggle, grid(rows), actionButton("diagnostics", t("查看诊断日志 ↗", "View diagnostic logs ↗")),
    element("span", t("完成或取消添加模型后，可在设置中查看诊断日志。",
      "Finish or cancel model creation to view diagnostic logs in Settings."), "sc-diag-locked"));
  block.onkeydown = event => {
    if ((event.repeat || event.isComposing || event.keyCode === 229) && (event.key === "Enter" || event.key === " ")) event.preventDefault();
  };
  block.append(main, details);
  bindContextMenu(block, () => {
    const items = [disclosureItem(details), controlItem(copy, copyLabel)];
    if (repair.getClientRects().length) items.push(controlItem(repair));
    return { items };
  });
  return block;
}

export function failureCapsule(f: Failure, destination?: Destination, cause?: string, fields: Receipt = []) {
  const { summary, action } = failureInfo(f);
  return diagnosticBlock(cause ?? summary, [...receipt(f), ...fields], destination ?? action, !!cause || f.category === "rate_limit");
}

export function appendInspectionFailure(host: HTMLElement, error: unknown) {
  const failure = inspectionFailure(error);
  if (failure) host.append(failureCapsule(failure, "diagnostics", undefined, inspectionFields(error)));
}

// Keep the same controls (and focus) while unrelated stream updates arrive.
export function failureSlot(destination?: Destination | ((f: Failure) => Destination)) {
  const host = element("div");
  host.hidden = true;
  let shown: Failure | undefined;
  let evidence: string | undefined;
  function show(failure?: Failure, fields?: Receipt) {
    const key = fields?.length ? JSON.stringify(fields) : undefined;
    if (shown === failure && evidence === key) return;
    shown = failure;
    evidence = key;
    host.hidden = !failure;
    const target = typeof destination === "function" ? failure && destination(failure) : destination;
    host.replaceChildren(...(failure ? [failureCapsule(failure, target, undefined, fields)] : []));
  }
  return { host, show, inspect: (error: unknown) => show(inspectionFailure(error), inspectionFields(error)) };
}
