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

const labels = new Map([
  ["none", t("无", "None")], ["minimal", t("最低", "Minimal")], ["low", t("低", "Low")],
  ["medium", t("中", "Medium")], ["high", t("高", "High")], ["xhigh", t("极高", "Extra High")],
  ["max", t("最大", "Max")], ["ultra", t("超高", "Ultra")], ["persistent", t("持续", "Persistent")],
]);

export function effortLabel(driver: string, level: string, defaultLevel?: string) {
  if (!officialEffortDriver(driver)) return level;
  const label = labels.get(level) ?? level;
  return level === defaultLevel ? label + t(" · 程序默认", " · Program default") : label;
}
