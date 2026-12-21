import { t } from "./i18n";
import type { SessionAgent, SessionState } from "./types";
import "./agent-mark.css";

// A live selection identifies the ACP driver, but not necessarily its profile.
export type Agent = SessionAgent | "acp";

export function driverAgent(driver: string, profile?: string): Agent {
  switch (driver) {
    case "native": case "codex": case "claude": case "antigravity": return driver;
    case "acp":
      if (profile === undefined) return "acp";
      return profile === "kimi-code" || profile === "local-command" ? profile : "unknown";
    default: return "unknown";
  }
}

export const agentNames: Record<Agent, string> = {
  native: t("StarsCode 原生 Agent", "StarsCode native agent"),
  codex: "Codex",
  claude: "Claude Code",
  antigravity: "Antigravity",
  "kimi-code": "Kimi Code",
  "local-command": t("自定义 ACP", "Custom ACP"),
  acp: t("通用 ACP", "Generic ACP"),
  unknown: t("未知 Agent", "Unknown agent"),
};

export const statusNames: Record<SessionState, string> = {
  running: t("运行中", "Running"),
  waiting: t("待处理", "Pending"),
  completed: t("已完成", "Completed"),
  failed: t("失败", "Failed"),
  cancelled: t("已取消", "Cancelled"),
  unresolved: t("失租待核实", "Lease lost · Verify"),
  unknown: t("状态未知", "Status unknown"),
};

// Original pictograms for a terminal, code brackets, lift, book and connector.
const paths: Record<Exclude<Agent, "native">, string> = {
  codex: "M4 5h16v14H4z M7.5 9l3 3-3 3 M13.5 15h3",
  claude: "M7 6l-5 6 5 6 M17 6l5 6-5 6 M14 4l-4 16",
  antigravity: "M4 12l8-8 8 8 M12 5v11 M4 17q8 7 16 0",
  "kimi-code": "M3 5q5-1 9 2 4-3 9-2v13q-5-1-9 2-4-3-9-2z M12 7v13 M6 9l3 1 M6 13l3 1",
  "local-command": "M8 3v5 M16 3v5 M5 8h14v2a7 7 0 0 1-14 0z M12 17v4",
  acp: "M6 8h12v8H6z M2 12h4 M18 12h4 M9 4v4 M15 4v4 M9 16v4 M15 16v4",
  unknown: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0 M9 9a3 3 0 1 1 4 3q-1 .4-1 2 M12 17v.1",
};

export function agentMark(agent: Agent) {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.classList.add("agent-mark");
  svg.dataset.agent = agent;
  svg.setAttribute("viewBox", agent === "native" ? "0 0 32 32" : "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  svg.setAttribute("focusable", "false");
  if (agent === "native") {
    const use = document.createElementNS(ns, "use");
    use.setAttribute("href", "#native-agent");
    svg.append(use);
  } else {
    const path = document.createElementNS(ns, "path");
    path.setAttribute("d", paths[agent]);
    svg.append(path);
  }
  return svg;
}

export function showAgent(target: HTMLElement, agent: Agent | undefined) {
  if (target.dataset.agent === agent && target.hidden === !agent) return;
  target.classList.add("agent-label");
  target.hidden = !agent;
  if (agent) {
    target.dataset.agent = agent;
    target.replaceChildren(agentMark(agent), agentNames[agent]);
  } else {
    delete target.dataset.agent;
    target.replaceChildren();
  }
}

export function markModel(button: HTMLButtonElement, agent: Agent | undefined) {
  const old = button.querySelector(":scope > .agent-mark");
  if (old && button.dataset.agent === agent) return;
  old?.remove();
  if (agent) {
    button.dataset.agent = agent;
    button.prepend(agentMark(agent));
  } else delete button.dataset.agent;
}
