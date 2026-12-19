import { supportsMethod } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { failureOf, failureSlot, programRepair } from "./failure";
import { official_setup_check } from "./bridge";
import { officialPrograms } from "./model-presets";
import { officialSlot } from "./official-discovery";
import { inspectionProblem } from "./provider-inspection";
import type { Negotiated, OfficialSetupCheckReport, OfficialSetupProduct } from "./types";

const policies = {
  unchecked: t("未检查本机配置。", "Local configuration not checked."),
  compatible: t("默认完全授权预检未发现本机配置冲突。发起对话时再核对所选权限。",
    "No local conflicts found for the default full access request. Your selected permissions are checked when you start a turn."),
  profile_missing: t("未找到官方程序的本机配置。请先在对应 CLI 中确认登录。",
    "No local configuration found for the official program. Confirm sign-in in its CLI."),
  provider_conflict: t("请核对本机服务商与模型配置是否符合程序要求。",
    "Check that the local provider and model settings meet the program’s requirements."),
  integrations_conflict: t("请核对本机集成、钩子和执行策略。",
    "Review local integrations, hooks and execution policies."),
  default_mode_required: t("尚未明确使用默认审批模式。请在 agy 的 /config 中将 Agent Mode 设为 Default。",
    "Default approval mode hasn’t been explicitly selected. Set Agent Mode to Default in agy’s /config."),
  policy_conflict: t("默认完全授权预检发现本机配置或机器策略冲突。请核对官方设置，也可选择按需审批。",
    "The default full access check found a local configuration or policy conflict. Check the program settings or choose Ask for approval."),
};

function describe({ local, product, verified_version, policy }: OfficialSetupCheckReport) {
  const program = officialPrograms[product];
  let message = policies[policy];
  if (product === "codex" && policy === "provider_conflict") {
    message = t("请核对服务商与机器策略。自定义服务商须设 requires_openai_auth=true，不能用认证命令、请求头或独立凭据覆盖官方登录。",
      "Check the provider and machine policy. For custom providers, set requires_openai_auth=true. Don’t override official sign-in with an authentication command, request headers or separate credentials.");
  }
  if (product === "codex" && policy === "integrations_conflict") {
    message = t("请核对集成的执行入口与安全策略。可以保留插件和 MCP 声明，危险钩子和执行规则会阻止启动。",
      "Check integration entry points and security policies. Plugins and MCP declarations can stay. Unsafe hooks and execution rules block startup.");
  }
  if (local.sha256 === "mismatch") return (locale === "zh-CN"
    ? `已找到 ${program}，文件与已验证版本不匹配。请核对版本和原生程序路径。`
    : `Found ${program}, but the file doesn’t match the verified version. Check the version and native executable path.`);
  switch (local.state) {
    case "missing": return (locale === "zh-CN"
      ? `未找到 ${program}。请确认已安装 CLI，或填写原生程序的绝对路径。`
      : `Couldn’t find ${program}. Make sure the CLI is installed or enter the absolute path to its native executable.`);
    case "unsafe": return t("程序位置未通过安全检查，请核对原生程序路径。",
      "The program location failed a safety check. Verify the native executable path.");
    case "unsupported": return t("当前平台不支持验证此程序。", "This platform can’t verify the program.");
    case "unknown": return t("无法核实本机程序或版本。", "Couldn’t verify the local program or version.");
    case "detected":
      if (local.sha256 !== "match" || local.version !== verified_version) {
        return locale === "zh-CN" ? `已找到 ${program}，版本未通过验证。` : `Found ${program}, but its version is unverified.`;
      }
      return (locale === "zh-CN"
        ? `默认程序 ${program} ${local.version}。${message}`
        : `Default program ${program} ${local.version}. ${message}`);
  }
}

export function officialSetup(root: HTMLElement, connection: () => Negotiated | undefined,
  target: () => OfficialSetupProduct | undefined, program: HTMLInputElement) {
  const status = root.querySelector("p")!;
  const problem = failureSlot(programRepair(program));
  root.append(problem.host);
  const action = root.querySelector("button")!;
  let pending: AbortController | undefined;

  function stop() {
    pending?.abort();
    pending = undefined;
    root.hidden = true;
    status.textContent = "";
    problem.show();
    status.classList.remove("warning");
    action.textContent = t("检查本机", "Check installation");
  }

  // Rendering may restore the button, but only a user selection or explicit
  // retry starts a new read. Controller identity also disambiguates A → B → A.
  async function update(selected = false) {
    const ack = connection();
    const product = target();
    if (!(ack?.mode === "persistent") || !product || document.hidden || !root.isConnected) return stop();
    root.hidden = false;
    action.hidden = !supportsMethod(ack, "official_setup_check");
    if (action.hidden) {
      problem.show();
      status.textContent = t("本次连接不支持检查默认配置。",
        "This connection can’t check the default configuration.");
      return;
    }
    if (!selected || pending) return;
    const controller = new AbortController();
    pending = controller;
    const current = () => pending === controller && !controller.signal.aborted && connection() === ack
      && target() === product && !document.hidden && !root.hidden && root.isConnected;
    action.textContent = t("取消检查", "Cancel check");
    problem.show();
    status.classList.remove("warning");
    status.textContent = t("正在只读检查本机程序和默认配置…",
      "Checking the local program and default configuration without changes…");
    try {
      const report = await officialSlot(product, () =>
        official_setup_check({ ack, current, signal: controller.signal, params: { product, timeout_ms: 10000 } }));
      if (!current()) return;
      status.textContent = describe(report);
      problem.show(report.failure);
      status.classList.toggle("warning", report.policy !== "compatible");
    } catch (error) {
      if (!current()) return;
      status.textContent = inspectionProblem(error) + t("。可离线保存。", ". You can save offline.");
      problem.show(failureOf(error));
      status.classList.add("warning");
    } finally {
      if (current()) {
        pending = undefined;
        action.textContent = t("重新检查", "Check again");
      }
    }
  }
  action.onclick = event => {
    if (!event.isTrusted || event.detail > 1) return;
    if (!pending) return void update(true);
    pending.abort();
    pending = undefined;
    action.textContent = t("重新检查", "Check again");
    status.textContent = t("已取消本机检查。", "Local check canceled.");
  };
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) stop();
    else void update();
  });
  return { update, stop };
}
