import { t } from "./i18n";
import type { createInspector } from "./inspector";

export const layoutLabels = {
  focus: t("专注", "Focus"), daily: t("日常", "Everyday"), review: t("审阅", "Review"),
};
export type Layout = keyof typeof layoutLabels;
export type Panels = Pick<ReturnType<typeof createInspector>, "dock" | "setDock"> & {
  setNavigation(open: boolean): void;
};
type Arrangement = ReturnType<Panels["dock"]> & { left: boolean };
const initial: Record<Layout, Arrangement> = {
  focus: { left: false, open: false, width: null },
  daily: { left: true, open: true, width: null },
  review: { left: true, open: true, width: 560 },
};

// Only these built-ins can run outside the palette. Bind a single allowed
// Ctrl+Shift combination, never an arbitrary serialized key event.
export const shortcuts = {
  newChat: t("新对话", "New conversation"),
  draft: t("聚焦聊天输入框", "Focus chat input"),
  model: t("切换模型 / 推理强度", "Switch model / reasoning effort"),
  overview: t("打开项目与会话概览", "Open project and session overview"),
  tasks: t("打开任务树", "Open task tree"),
  changes: t("查看项目改动", "Review project changes"),
  pending: t("跳到下一项待处理", "Jump to next pending item"),
  queue: t("待办与失败清单", "Review queue"),
  usage: t("用量与配额", "Usage & Quotas"),
  settings: t("设置", "Settings"),
  focus: t("专注布局", "Focus layout"),
  daily: t("日常布局", "Everyday layout"),
  review: t("审阅布局", "Review layout"),
};
export type Shortcut = keyof typeof shortcuts;
export const keyChoices = new Set("123456789AEFGHM");
export const keyName = (key: string) => "Ctrl+Shift+" + key;
export function shortcutKey(event: KeyboardEvent) {
  if (!event.ctrlKey || !event.shiftKey || event.altKey || event.metaKey) return;
  const key = /^Digit([1-9])$/.exec(event.code)?.[1] ?? (/^[a-z]$/i.test(event.key) ? event.key.toUpperCase() : "");
  if (keyChoices.has(key)) return key;
}

export const fields = {
  time: t("更新时间", "Updated time"), branch: t("分支", "Branch"),
  agent: t("助手", "Agent"), workflow: t("工作流", "Workflow"),
  model: t("模型", "Model"),
};
export const tools = {
  attach: t("添加附件", "Add attachments"),
  options: t("高级任务选项", "Advanced task options"),
  steer: t("草稿与引导", "Draft and guidance"),
};
export type Tool = keyof typeof tools;
const toolIds = Object.keys(tools) as Tool[];
const key = "starscode.workbench.v1";

export function defaultPreferences() {
  return {
    pins: [] as string[], keys: {} as Partial<Record<Shortcut, string>>,
    fields: { time: true, branch: true, agent: false, workflow: false, model: false },
    order: [...toolIds], hidden: [] as Tool[], layouts: { ...initial }, navigation: true,
  };
}
export type Preferences = ReturnType<typeof defaultPreferences>;

export function readPreferences(pinnable: Set<string>): Preferences {
  const raw = localStorage.getItem(key);
  if (raw === null) return defaultPreferences();
  const value: Preferences = JSON.parse(raw);
  // Adding an optional column must not reset existing shortcuts or layouts.
  if (!Object.hasOwn(value.fields, "model")) value.fields.model = false;
  const unique = (ids: string[], allowed: Set<string>) => Array.isArray(ids)
    && ids.length <= allowed.size && new Set(ids).size === ids.length && ids.every(id => allowed.has(id));
  const exact = (source: object, sample: object) => Object.keys(source).length === Object.keys(sample).length
    && Object.keys(sample).every(id => Object.hasOwn(source, id));
  const valid = ({ left, open, width }: Arrangement) => typeof open === "boolean" && typeof left === "boolean"
    && (width === null || Number.isInteger(width) && width >= 288 && width <= 672);
  const allowedTools = new Set(toolIds);
  if (!exact(value, defaultPreferences()) || !unique(value.pins, pinnable)
      || !unique(value.order, allowedTools) || value.order.length !== toolIds.length || !unique(value.hidden, allowedTools)
      || !exact(value.fields, fields) || !Object.values(value.fields).every(flag => typeof flag === "boolean")
      || !exact(value.layouts, initial) || !Object.values(value.layouts).every(item => exact(item, initial.daily) && valid(item))
      || typeof value.navigation !== "boolean" || typeof value.keys !== "object" || Array.isArray(value.keys)
      || !Object.keys(value.keys).every(id => Object.hasOwn(shortcuts, id))
      || !unique(Object.values(value.keys), keyChoices)) throw new Error();
  return value;
}

export function savePreferences(value: Preferences) {
  const data = JSON.stringify(value);
  localStorage.setItem(key, data);
  if (localStorage.getItem(key) !== data) throw new Error();
}
