import { t } from "./i18n";
import { agentMark, driverAgent } from "./agent-mark";
import { validThoughtLevel } from "./effort";
import { managedByProgram } from "./acp-command";
import { permissionNames } from "./first-setup";
import { officialProducts, productFor } from "./model-presets";
import { antigravityImageHint, element } from "./turn";
import type { ACPInspectReport, Capability, Negotiated, OfficialCLICheckReport, OfficialModelsDiscoverReport, ProviderView } from "./types";

const supported = t("支持", "Supported");
const conditional = t("有条件", "Conditional");
const unknown = t("未探测", "Not checked");
const unavailable = t("不可用", "Unavailable");

// Match the driver exactly. Duplicate categories cannot identify a unique setter.
export function option(report: ACPInspectReport | undefined, category: string) {
  const matches = report?.options.filter(o => (o.category ?? o.id) === category);
  return matches?.length === 1 ? matches[0] : undefined;
}

export function currentLevels(report?: ACPInspectReport) {
  const model = option(report, "model")?.current_value;
  const choices = option(report, "thought_level")?.values.map(v => v.value).filter(validThoughtLevel);
  if (model && model !== "@default" && choices?.length) return { model, choices };
}

// The saved connection and a single observation are separate from the live turn.
export function agentCapabilities(provider: ProviderView, connection: () => Negotiated | undefined) {
  const product = productFor(provider);
  const command = product === "local-command";
  const agy = product === "antigravity";
  const managed = product === "codex" || product === "claude";
  const program = product ? officialProducts[product] : t("ACP · 缺少产品", "ACP · Missing profile");
  const root = element("section", "", "agent-summary");
  const top = element("div", "", "line");
  const version = element("span");
  const login = command ? managedByProgram : (provider.auth_mode ?? (agy ? "local" : "isolated")) === "local"
    ? t("本机登录", "Local sign-in") : t("隔离登录", "Isolated sign-in");
  const access = command ? managedByProgram : permissionNames[provider.permission_mode ?? "full"];
  top.append(agentMark(driverAgent(provider.driver ?? "native", provider.acp_profile)), element("strong", program), version);
  const details = element("details");
  const list = element("dl");
  details.append(element("summary", t("程序来源与能力", "Program source and capabilities")));
  if (!command) details.append(element("pre", provider.executable, "acp-preview"));
  details.append(list);
  root.append(top, element("p", [
    t("已保存", "Saved"), command ? t("登录与权限由程序管理", "Program-managed sign-in and permissions") : login + " · " + access,
    t("模型 ", "Models ") + (provider.model_ids?.length ?? 0),
    provider.acp_mode && t("模式 ", "Mode ") + provider.acp_mode,
  ].filter(Boolean).join(" · "), "setup-hint"), details);

  let cli: OfficialCLICheckReport | undefined;
  let discovery: OfficialModelsDiscoverReport | undefined;
  let probe: ACPInspectReport | undefined;
  function render() {
    const ack = connection();
    const has = (cap: Capability) => !!ack?.capabilities.includes(cap);
    const installed = discovery?.programs.find(item => item.id === discovery?.installation_id);
    const current = probe;
    const reported = !!current?.capabilities;
    const local = cli?.local;
    const number = reported ? current.agent_version : local ? local.version : installed?.version;
    const source = reported ? t("程序自报", "Self-reported") : local?.state === "detected" && local.sha256 === "not_applicable"
      ? t("包声明版本，未核实", "Package version, unverified") : local ? t("本机检查", "Local check") : installed
      ? ({ path: "PATH", desktop: t("桌面版", "Desktop"), npm: "npm", standalone: t("独立安装", "Standalone"),
          configured: t("已保存路径", "Saved path") })[installed.source] : "";
    const state = number || (probe || cli || discovery ? t("版本未知", "Unknown version") : t("版本未探测", "Version not checked"));
    version.textContent = [probe?.agent_name, state, source].filter(Boolean).join(" · ");
    list.replaceChildren();
    const row = (label: string, status: string, note = "") => {
      const item = element("dd");
      const mark = element("strong", status);
      if (status === unavailable) mark.className = "unavailable";
      item.append(mark);
      if (note) item.append(" · ", note);
      list.append(element("dt", label), item);
    };
    row(t("程序来源", "Source"), command ? t("自定义路径", "Custom path") : t("内置接入", "Built-in integration"),
      command ? t("要求 ACP 1 · 不校验发行版本", "Requires ACP 1 · Release unverified")
        : (cli ? cli.compatibility === "verified" : installed?.state === "verified") ? t("版本已校验", "Version verified")
        : t("版本未确认，可手动检查本机版本", "Version unconfirmed. Check the local version manually"));
    row(t("登录", "Sign-in"), login, discovery?.state === "signed_out" ? t("未登录", "Signed out")
      : t("请在程序内登录，未核实账号身份", "Sign in with the program. Identity not verified"));
    row(t("权限", "Permissions"), access, command ? t("原生模式不代表固定权限", "Native modes have no assumed permissions")
      : t("权限调整保存后从下轮生效", "Saved permission changes apply from the next turn"));
    row(t("对话", "Chat"), product ? conditional : unavailable, managed
      ? t("持久化 agent 对话，不限步数", "Persistent agent chat without step limits")
      : t("持久化 agent 对话，宿主规则为空，不限步数", "Persistent agent chat without host rules or step limits"));
    row(t("严格只读", "Strict read-only"), unavailable);
    row(t("模型", "Models"), product ? supported : unavailable, command
      ? t("@default 沿用程序默认，可手填或检查后选择", "@default uses the program default. Enter IDs or check to select")
      : t("可手填，列表不保证账号权限", "Manual IDs accepted. Account access unverified"));
    if (command) {
      row(t("程序模式", "Program mode"), current?.state !== "ok" ? unknown : option(current, "mode") ? supported : unavailable,
        provider.acp_mode ?? t("程序默认", "Program default"));
    }
    const savedLevels = Object.values(provider.supported_efforts ?? {}).some(values => values.length);
    const levels = command && !savedLevels ? current?.state !== "ok" ? unknown : currentLevels(current) ? conditional : unavailable : conditional;
    row(t("推理强度", "Reasoning effort"), (command || managed) && has("core") ? levels : unavailable,
      agy ? t("使用对应档位的完整模型名", "Use the full model name for each variant")
      : managed ? t("按模型核对程序返回的档位和离线配置", "Checked per model against program reports and offline settings")
      : command ? t("仅限对应模型的已保存档位", "Only saved levels for the exact model") : "");
    row(t("恢复会话", "Resume"), command ? !reported ? unknown : current.resume_method ? conditional : unavailable : conditional,
      command ? reported ? current.resume_method ?? t("程序未声明", "Not advertised") : t("以会话协商为准", "Negotiated per session")
      : t("原绑定有效且程序接受", "Requires original binding and program acceptance"));
    row(t("文字交接", "Text handoff"), has("core") ? conditional : unavailable,
      t("普通对话，独立上下文", "Ordinary chats, separate context"));
    row(t("审批", "Approvals"), !agy && has("core") ? conditional : unavailable,
      agy ? t("无人工审批通道，需确认的操作被拒绝", "No approval bridge. Actions needing confirmation are denied")
        : t("程序实际发出的可核验请求需你决定", "Decide verified requests sent by the program"));
    row(t("提问", "Questions"), (managed || command) && has("core") ? conditional : unavailable,
      command ? t("简单表单逐项回答，可拒答，复核后提交", "Simple forms support decline and review before submission") : "");
    row(t("用量", "Usage"), managed || provider.driver === "acp" ? conditional : unavailable,
      provider.driver === "acp" ? t("仅展示上下文和可选的会话费用快照，不计作单轮账单", "Context and optional session cost snapshots only, no per-turn billing")
        : managed ? t("按程序回报统计", "As reported by the program") : "");
    const image = current?.capabilities?.image;
    row(t("图片输入", "Image input"), !product || agy || !has("media") || image === false ? unavailable : conditional,
      agy ? antigravityImageHint
      : product === "codex" ? t("每轮最多 16 张，单张 10 MiB", "Up to 16 per turn, 10 MiB each")
      : product === "claude" ? t("每轮最多 16 张，单张 5 MiB，编码后整条消息最多 20 MiB", "Up to 16 per turn, 5 MiB each, 20 MiB per encoded message")
      : image === false ? t("本次握手未声明图片输入", "Image input was not advertised")
      : image ? t("已声明 promptCapabilities.image，每轮最多 64 张，单张 10 MiB，编码后请求最多 32 MiB。以实际会话为准。",
        "Advertised promptCapabilities.image. Up to 64 per turn, 10 MiB each, 32 MiB per encoded request, subject to session negotiation.")
      : t("按会话的 promptCapabilities.image 协商，未确认时桌面最多 1 张、5 MiB",
        "Negotiated via promptCapabilities.image. Until confirmed, the desktop allows one image up to 5 MiB."));
    row(t("专用绘图工具", "Drawing tool"), managed && has("media") ? conditional : unavailable);
    row(t("分派子任务", "Delegate subtasks"), managed || command ? conditional : unavailable,
      command ? t("普通对话可通过 stdio MCP 分派子任务，也可作为无模板子代理执行子任务。受权限和任务树预算限制。",
        "In regular chats, the agent can delegate subtasks via stdio MCP or work as a subagent without a profile, subject to permissions and task limits.") : "");
    row(t("群星工作流", "Workflows"), managed && has("workflows") ? conditional : unavailable);
    row(t("隔离首发选模", "Isolated first-turn selection"), managed ? conditional : unavailable,
      command ? t("仅无模板对话", "Chats without templates only") : "");
    row(t("引导", "Steering"), has("core") ? conditional : unavailable,
      product === "codex" ? t("符合条件时与 Native 一样可在当轮接收，否则排队", "Like Native, accepts live input when eligible, otherwise queued")
        : t("排队到下一轮", "Queued for the next turn"));
  }
  render();
  return {
    root, render,
    version(report?: OfficialCLICheckReport) { cli = report; render(); },
    models(report?: OfficialModelsDiscoverReport) { discovery = report; render(); },
    inspected(report?: ACPInspectReport) { probe = report; render(); },
  };
}
