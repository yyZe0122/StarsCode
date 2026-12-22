import { t } from "./i18n";

export function officialEffortDriver(driver?: string): driver is "codex" | "claude" {
  return driver === "codex" || driver === "claude";
}

export function validThoughtLevel(level: string) {
  return typeof level === "string" && /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/.test(level);
}

// This range only preserves existing offline declarations. Never use it
// to generate options for a model or to filter a program's response.
export function offlineEffort(driver: string, level: string) {
  return officialEffortDriver(driver) && (["low", "medium", "high", "xhigh", "max"].includes(level)
    || driver === "codex" && ["none", "minimal", "ultra", "persistent"].includes(level));
}

export function effortLabel(_driver: string, level: string, defaultLevel?: string) {
  return level === defaultLevel ? level + t(" · 程序默认", " · Program default") : level;
}
