import { official_setup_check } from "./bridge";
import { officialPrograms } from "./model-presets";
import { officialSlot } from "./official-discovery";
import { inspectionProblem } from "./provider-inspection";
import type { Negotiated, OfficialSetupCheckReport, OfficialSetupProduct } from "./types";

const policies = {
  unchecked: "未检查本机配置。",
  compatible: "本机默认配置未发现冲突。",
  profile_missing: "未找到官方程序的本机配置。请先在对应 CLI 中确认登录。",
  provider_conflict: "请核对本机服务商与模型配置是否符合程序要求。",
  integrations_conflict: "请核对本机集成、钩子和执行策略。",
  default_mode_required: "尚未明确使用默认审批模式。请在 agy 的 /config 中将 Agent Mode 设为 Default。",
  policy_conflict: "本机配置或机器策略不符合要求，请核对官方设置。",
};

function describe({ local, product, verified_version, policy }: OfficialSetupCheckReport) {
  const program = officialPrograms[product];
  let message = policies[policy];
  if (product === "codex" && policy === "provider_conflict") {
    message = "请核对服务商与机器策略。自定义服务商须设 requires_openai_auth=true，不能用认证命令、请求头或独立凭据覆盖官方登录。";
  }
  if (product === "codex" && policy === "integrations_conflict") {
    message = "请核对集成的执行入口与安全策略。可以保留插件和 MCP 声明，危险钩子和执行规则会阻止启动。";
  }
  if (local.sha256 === "mismatch") return `已找到 ${program}，文件与已验证版本不匹配。请核对版本和原生程序路径。`;
  switch (local.state) {
    case "missing": return `未找到 ${program}。请确认已安装 CLI，或填写原生程序的绝对路径。`;
    case "unsafe": return "程序位置未通过安全检查，请核对原生程序路径。";
    case "unsupported": return "当前平台不支持验证此程序。";
    case "unknown": return "无法核实本机程序或版本。";
    case "detected":
      if (local.sha256 !== "match" || local.version !== verified_version) return `已找到 ${program}，版本未通过验证。`;
      return `默认程序 ${program} ${local.version}。${message}`;
  }
}

export function officialSetup(root: HTMLElement, connection: () => Negotiated | undefined,
  target: () => OfficialSetupProduct | undefined) {
  const status = root.querySelector("p")!;
  const action = root.querySelector("button")!;
  let pending: AbortController | undefined;

  function stop() {
    pending?.abort();
    pending = undefined;
    root.hidden = true;
    status.textContent = "";
    status.classList.remove("warning");
    action.textContent = "检查本机";
  }

  // Rendering may restore the button, but only a user selection or explicit
  // retry starts a new read. Controller identity also disambiguates A → B → A.
  async function update(selected = false) {
    const ack = connection();
    const product = target();
    if (!ack?.capabilities.includes("official_local_auth") || !product || document.hidden || !root.isConnected) return stop();
    root.hidden = false;
    action.hidden = !ack.capabilities.includes("official_setup_check");
    if (action.hidden) {
      status.textContent = "本次连接不支持检查默认配置。";
      return;
    }
    if (!selected || pending) return;
    const controller = new AbortController();
    pending = controller;
    const current = () => pending === controller && !controller.signal.aborted && connection() === ack
      && target() === product && !document.hidden && !root.hidden && root.isConnected;
    action.textContent = "取消检查";
    status.classList.remove("warning");
    status.textContent = "正在只读检查本机程序和默认配置…";
    try {
      const report = await officialSlot(product, () =>
        official_setup_check({ ack, current, signal: controller.signal, params: { product, timeout_ms: 5000 } }));
      if (!current()) return;
      status.textContent = describe(report);
      status.classList.toggle("warning", report.policy !== "compatible");
    } catch (error) {
      if (!current()) return;
      status.textContent = inspectionProblem(error) + "。可离线保存。";
      status.classList.add("warning");
    } finally {
      if (current()) {
        pending = undefined;
        action.textContent = "重新检查";
      }
    }
  }
  action.onclick = event => {
    if (!event.isTrusted || event.detail > 1) return;
    if (!pending) return void update(true);
    pending.abort();
    pending = undefined;
    action.textContent = "重新检查";
    status.textContent = "已取消本机检查。";
  };
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) stop();
    else void update();
  });
  return { update, stop };
}
