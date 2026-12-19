import { supportsMethod } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { failureSlot } from "./failure";
import { model_metadata_refresh, official_cli_check } from "./bridge";
import { officialProducts } from "./model-presets";
import { element } from "./turn";
import type {
  BridgeError, ModelMetadataRefreshReport, Negotiated, OfficialCLICheckParams, OfficialCLICheckReport,
} from "./types";
import "./inspection-updates.css";

interface Options {
  ack: Negotiated;
  current: () => boolean;
}

type Target = Pick<OfficialCLICheckParams, "provider_id" | "expected_revision"> & {
  version?: (report?: OfficialCLICheckReport) => void;
};
type Panel = { element: HTMLElement; dispose(): void };

const unconfirmed = t("公共模型限额刷新结果未确认。缓存可能已更新，请先核实，勿重复刷新。",
  "Public limit refresh unconfirmed. The cache may have changed. Verify before refreshing again.");
const messages = new Map(Object.entries({
  inspection_busy: t("已有检查正在进行或并发检查已达上限，请稍后再试。",
    "A check is already in progress or the concurrency limit has been reached. Try again later."),
  unknown_provider: t("未找到已保存的实例，请核对实例 ID。",
    "Saved instance not found. Check the instance ID."),
  config_conflict: t("配置或凭据已变化，请刷新设置并重新选择实例。",
    "Configuration or credentials changed. Refresh settings and select the instance again."),
  config_invalid: t("已保存的配置无效，请核对实例设置。",
    "Invalid saved configuration. Check the instance settings."),
  config_io_error: t("无法读取配置，请检查文件和访问权限。",
    "Can’t read the configuration. Check the file and access permissions."),
  config_unsafe: t("配置文件未通过安全检查。", "The configuration file failed a safety check."),
  credential_unavailable: t("无法读取所引用的凭据。", "Can’t read the referenced credentials."),
  invalid_argument: t("检查参数无效，请刷新设置。", "Invalid check parameters. Refresh settings."),
  unsupported_command: t("本次连接不支持这项检查。", "This connection doesn’t support this check."),
  instance_changed: t("本机 Core 已更换，请重新打开设置。", "The local Core changed. Reopen settings."),
  core_closing: t("本机 Core 正在关闭。", "The local Core is shutting down."),
  not_connected: t("本机 Core 未连接。", "Not connected to the local Core."),
  closed: t("连接已关闭。", "Connection closed."),
  transport_error: t("检查连接中断。", "Check connection interrupted."),
  protocol_error: t("检查请求或回执未通过校验。", "The check request or response failed validation."),
  cancelled: t("已取消。", "Canceled."),
  deadline_exceeded: t("检查超时。", "Check timed out."),
  forbidden: t("发布源拒绝访问。", "The release source denied access."),
  rate_limited: t("请求过于频繁，请稍后再试。", "Too many requests. Try again later."),
  remote_unavailable: t("远端服务不可用。", "Remote service unavailable."),
  redirect_blocked: t("已阻止重定向。", "Redirect blocked."),
  response_invalid: t("远端响应无效。", "Invalid remote response."),
  response_too_large: t("远端响应过大。", "Remote response too large."),
}));

// Mount once in the window's settings body, outside replaceable panels.
// Only unresolved local IDs survive a panel change, never a window close.
export const metadataRefreshReceipts = element("div", "", "metadata-refresh-receipts");

function rememberRefresh(id: string) {
  const note = element("div", "", "warning");
  note.setAttribute("role", "alert");
  const dismiss = element("button", t("已核实，关闭提示", "Verified, dismiss"));
  dismiss.type = "button";
  dismiss.onclick = (event) => {
    if (event.isTrusted) note.remove();
  };
  const request = element("p", t("本机请求 ID  ", "Local request ID  "));
  request.append(element("code", id));
  note.append(element("p", unconfirmed), request, dismiss);
  metadataRefreshReceipts.append(note);
}

function localTime(at: string) {
  return new Date(at).toLocaleString(locale, { hour12: false });
}

function cacheResult(report: ModelMetadataRefreshReport) {
  const list = element("dl", "", "fields");
  const stored = report.cache === "stored";
  const reason = report.reason === "catalog_too_small" ? t("模型数少于内嵌目录", "Fewer models than in the built-in catalog") : t("缓存写入失败", "Cache write failed");
  list.append(
    element("dt", t("模型数", "Model count")), element("dd", report.model_count.toLocaleString(locale)),
    element("dt", t("本机缓存", "Local cache")), element("dd", stored ? t("已更新", "Updated") : t("未改变 · ", "Unchanged · ") + reason, stored ? "stored" : "unchanged"),
    element("dt", t("生效范围", "Applies to")), element("dd", report.effective_for === "next_snapshot"
      ? t("首次成功加载快照时读取当时的缓存。已有快照须重启 Core 才能采用新限额。",
        "The first successful snapshot uses the cache available at load time. Restart Core to use new limits with an existing snapshot.")
      : t("本次限额不生效。", "These limits will not apply.")),
  );
  return list;
}

export function versionResult(report: OfficialCLICheckReport) {
  const { product, local, verified_version, compatibility, upstream, update_available } = report;
  const products = { ...officialProducts, acp: "ACP", "": t("不支持此实例", "Unsupported instance") };
  const states = {
    missing: t("未找到程序", "Program not found"), unsafe: t("程序位置未通过安全检查", "Program location failed a safety check"),
    unknown: t("无法确认", "Unknown"), unsupported: t("不支持", "Unsupported"),
  };
  const hashes = {
    match: t("原生程序校验通过", "Native executable verified"), mismatch: t("未通过校验", "Verification failed"),
    unsupported_platform: t("不支持当前平台", "Unsupported platform"), unknown: t("无法确认", "Unknown"), not_applicable: t("不适用", "Not applicable"),
  };
  const compatibilityText = {
    verified: t("与已验证版本一致", "Matches the verified version"),
    unverified: t("与已验证版本不同，兼容性未经验证", "Different version. Compatibility unverified."),
    unknown: t("无法确认", "Unknown"),
  };
  const releases = { not_checked: t("未查询", "Not queried"), unsupported: t("不支持", "Unsupported"), unknown: t("查询失败", "Query failed") };
  const list = element("dl", "", "fields");
  function row(label: string, value: string) {
    list.append(element("dt", label), element("dd", value));
  }
  row(t("最近回执", "Last result"), localTime(report.checked_at));
  row(t("产品", "Product"), products[product]);
  if (local.sha256 === "mismatch") {
    row(t("程序", "Program"), t("已找到，但文件与已验证的版本不匹配。请核对版本和原生程序路径。",
      "Found a file that doesn’t match the verified version. Check the version and native executable path."));
  } else if (local.state === "missing" && product === "codex") {
    row(t("程序", "Program"), t("找不到 codex.exe。使用 npm 安装时，请指定原生 codex.exe 的完整路径，不能选 .cmd 或 .ps1 启动脚本。",
      "Couldn’t find codex.exe. For npm installs, specify the full path to the native codex.exe instead of a .cmd or .ps1 launcher."));
  } else if (local.state === "missing" && product === "antigravity") {
    row(t("程序", "Program"), t("找不到 agy。请检查 Antigravity CLI 的安装和路径。仅安装桌面应用无法启动 CLI 对话。",
      "Couldn’t find agy. Check the Antigravity CLI installation and path. The desktop app alone can’t start CLI conversations."));
  } else {
    row(t("本机版本", "Local version"), local.state === "detected" ? local.version : states[local.state]);
  }
  if (verified_version) row(t("登录状态", "Sign-in status"), t("未验证。本次仅检查程序，不访问账号。",
    "Unverified. This check only inspects the program and doesn’t access your account."));
  row(t("程序校验", "Program verification"), hashes[local.sha256]);
  row(t("StarsCode 已验证", "Verified by StarsCode"), verified_version || t("无", "None"));
  row(t("兼容性", "Compatibility"), compatibilityText[compatibility]);
  const release = upstream.state === "available" ? upstream.version : releases[upstream.state];
  const unknown429 = report.failure?.category === "unclassified" && report.failure.code === "http_unknown" && report.failure.http_status === 429;
  const reason = upstream.reason && !(unknown429 && upstream.reason === "rate_limited") && messages.get(upstream.reason);
  row(t("上游版本", "Upstream version"), reason ? release + " · " + reason : release);
  if (upstream.checked_at !== null) row(t("查询时间", "Checked at"), localTime(upstream.checked_at));
  row(t("版本比较", "Comparison"), update_available === null ? t("无法比较", "Can’t compare")
    : update_available ? t("上游版本较新", "Newer version available") : t("上游版本不高于本机", "Local version is the same or newer"));
  return list;
}

export function createMetadataRefresh(options: Options): Panel {
  return createPanel(options);
}

export function createOfficialCLICheck({ ack, current, provider_id, expected_revision, version }: Options & Target): Panel {
  const target = expected_revision === undefined ? { provider_id } : { provider_id, expected_revision };
  return createPanel({ ack, current }, { ...target, ...(version && { version }) });
}

function createPanel({ ack, current }: Options, target?: Target): Panel {
  const method = target ? "official_cli_check" : "model_metadata_refresh";
  const root = element("section", "", "inspection-updates");
  const heading = element("h3", target ? t("官方 CLI 版本 · ", "Official CLI version · ") : t("公共模型限额", "Public model limits"));
  if (target) heading.append(element("bdi", target.provider_id));
  const hint = target
    ? t("本机检查只读安装信息，不启动程序或验证登录。联网时匿名查询 GitHub（Codex、Kimi Code、Antigravity CLI）或 npm（Claude Code）的正式版，不会安装或升级。",
      "Local checks read installation details without starting the program or verifying sign-in. Online checks anonymously query stable releases on GitHub (Codex, Kimi Code, Antigravity CLI) or npm (Claude Code). Nothing is installed or updated.")
    : t("匿名读取 models.dev/models.json，刷新上下文和输出上限缓存。不发送实例凭据，不改变当前快照。",
      "Fetch models.dev/models.json anonymously to refresh cached context and output limits. No instance credentials are sent. The current snapshot stays unchanged.");
  const actions = element("div", "", "line");
  actions.setAttribute("role", "group");
  actions.setAttribute("aria-label", heading.textContent);
  const status = element("p", "", "setup-hint");
  const problem = failureSlot("diagnostics");
  status.setAttribute("role", "status");
  const result = element("div");
  let pending: AbortController | undefined;
  let disposed = false;
  const live = () => !disposed && root.isConnected && !root.hidden && current();

  function button(label: string, click: (node: HTMLButtonElement) => void) {
    const node = element("button", label);
    node.type = "button";
    node.onclick = (event) => {
      if (event.isTrusted && event.detail <= 1 && live()) click(node);
    };
    return node;
  }
  actions.onkeydown = (event) => {
    if ((event.repeat || event.isComposing) && (event.key === "Enter" || event.key === " ")) event.preventDefault();
  };
  const controls = target
    ? [button(t("检查本机版本", "Check local version"), node => void run(node, false)), button(t("联网查询上游版本", "Check upstream online"), node => void run(node, true))]
    : [button(t("联网刷新公共限额", "Refresh limits online"), node => void run(node, false))];
  const cancel = button(target ? t("取消版本检查", "Cancel version check") : t("取消限额刷新", "Cancel refresh"), () => {
    if (!pending || pending.signal.aborted) return;
    status.textContent = t("正在取消，等待本次回执…", "Canceling, waiting for a response…");
    cancel.setAttribute("aria-disabled", "true");
    pending.abort();
  });
  cancel.hidden = true;
  actions.append(...controls, cancel);

  async function run(trigger: HTMLButtonElement, upstream: boolean) {
    if (pending) return;
    const controller = new AbortController();
    pending = controller;
    const call = { ack, current: () => pending === controller && live(), signal: controller.signal };
    const name = trigger.textContent;
    if (!upstream) result.replaceChildren();
    problem.show();
    status.classList.remove("warning");
    status.textContent = (locale === "zh-CN" ? `正在${name}…` : `${name}…`);
    cancel.hidden = false;
    if (document.activeElement === trigger) cancel.focus();
    for (const control of controls) control.disabled = true;
    try {
      const report = target
        ? await official_cli_check({ ...call, params: { provider_id: target.provider_id, check_upstream: upstream,
          ...(target.expected_revision && { expected_revision: target.expected_revision }) } })
        : await model_metadata_refresh({ ...call, params: {} });
      // A confirmed publication can race cancellation. Use the original receipt.
      if (!call.current()) return;
      if ("cache" in report) {
        status.textContent = `${name} · ${localTime(report.checked_at)}`;
        result.replaceChildren(cacheResult(report));
      } else {
        const failed = report.upstream.state === "unknown";
        status.classList.toggle("warning", failed);
        status.textContent = failed ? t("上游查询失败，已保留本机检查结果。", "Upstream query failed. Local results retained.") : name;
        result.replaceChildren(versionResult(report));
        problem.show(report.failure);
        target?.version?.(report);
      }
    } catch (error) {
      const failure = error as BridgeError | null;
      const code = failure?.code ?? "";
      const id = failure?.request_id;
      const request = typeof id === "string" && /^[A-Za-z0-9_.:-]{1,64}$/.test(id) ? id : "";
      const unresolved = !target && code === "run_unresolved";
      if (unresolved && request) rememberRefresh(request);
      if (!call.current()) return;
      if (unresolved && request && metadataRefreshReceipts.isConnected) {
        status.textContent = "";
        return;
      }
      if (code === "config_conflict" || code === "unknown_provider") {
        result.replaceChildren();
        target?.version?.();
      }
      status.classList.add("warning");
      problem.show(failure?.failure);
      const message = unresolved ? unconfirmed : name + " · " + (messages.get(code) ?? t("未能取得检查结果。", "Couldn’t get the check results."));
      status.textContent = message + (request ? t("\n本机请求 ID  ", "\nLocal request ID  ") + request : "")
        + (result.childElementCount ? t("\n以下为上一次的检查结果。", "\nPrevious results are shown below.") : "");
    } finally {
      if (call.current()) {
        for (const control of controls) control.disabled = false;
        if (document.activeElement === cancel) trigger.focus();
        cancel.hidden = true;
        cancel.removeAttribute("aria-disabled");
      }
      pending = undefined;
    }
  }

  root.hidden = !supportsMethod(ack, method);
  root.append(heading);
  if (target && supportsMethod(ack, "config_apply") && !target.expected_revision?.trim()) {
    root.append(element("p", t("请刷新设置并重新选择已保存的实例。",
      "Refresh settings and select a saved instance again."), "setup-hint"));
  } else {
    root.append(element("p", hint, "setup-hint"), actions, status, problem.host, result);
  }
  return {
    element: root,
    dispose() {
      disposed = true;
      target?.version?.();
      pending?.abort();
      root.remove();
    },
  };
}
