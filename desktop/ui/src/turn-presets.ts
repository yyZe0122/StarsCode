import { validBusinessId } from "./business-id";
import { sensitiveText } from "./edit-queue";
import { officialEffortDriver, validThoughtLevel } from "./effort";
import { t } from "./i18n";
import { workspacePathKey, type ThreadSession } from "./session";
import { validWorkflowModel } from "./workflow-types";
import type { ProfileRef } from "./types";

// Keep the reference kind so a removed configured model cannot silently
// become an arbitrary pass-through key on a provider that accepts both.
export type PresetModel = { driver: string; model: string; manual?: true };
export interface TurnPreset {
  id: string;
  name: string;
  main?: PresetModel;
  effort?: string;
  child?: PresetModel;
  role?: string;
  star?: { ref: ProfileRef; origin?: string };
}

const key = "starscode.turn-presets.v1";
const readError = t("常用组合读取失败，未套用项目默认。更改仅在本窗口保留。",
  "Couldn’t read presets. Project defaults were skipped. Changes are kept in this window only.");
const writeError = t("常用组合未能写入本机。更改仅在本窗口保留。",
  "Couldn’t save presets locally. Changes are kept in this window only.");

export function projectKeys(session: ThreadSession) {
  const project = session.workspaceProject;
  const path = "path:" + workspacePathKey(project?.project_root || session.workspace);
  return project?.project_id ? ["id:" + project.project_id, path] : [path];
}

export function starOrigins(session: ThreadSession, scope: ProfileRef["scope"]) {
  if (scope === "global") return [];
  if (scope === "project") return projectKeys(session);
  const directory = session.indexedKey(session.workspace);
  const path = "workspace:" + workspacePathKey(session.workspace);
  return directory ? ["workspace:" + directory, path] : [path];
}

function fields(value: object, allowed: string[]) {
  return !!value && typeof value === "object" && !Array.isArray(value) && Object.keys(value).every(k => allowed.includes(k));
}

function validModel(value: PresetModel) {
  return fields(value, ["driver", "model", "manual"]) && validWorkflowModel(value.model)
    && ["native", "codex", "claude", "acp", "antigravity"].includes(value.driver)
    && (value.manual === undefined || value.manual === true);
}

function validKey(value: string, workspace = false) {
  return typeof value === "string" && (workspace ? /^workspace:.+$/ : /^(id|path):.+$/).test(value) && !sensitiveText(value);
}

function validPreset(item: TurnPreset) {
  if (!fields(item, ["id", "name", "main", "effort", "child", "role", "star"])
    || !validBusinessId(item.id) || !validBusinessId(item.name) || item.name !== item.name.trim()
    || sensitiveText(JSON.stringify(item))
    || item.main !== undefined && !validModel(item.main)
    || item.effort !== undefined && (!item.main || typeof item.effort !== "string" || !item.effort
      || officialEffortDriver(item.main.driver) && !validThoughtLevel(item.effort)
      || item.effort.trim() !== item.effort || /[\p{Cc}\p{Cs}]/u.test(item.effort))
    || item.child !== undefined && !validModel(item.child)
    || item.role !== undefined && (!validBusinessId(item.role) || item.role === "web")) return false;
  if (item.star === undefined) return true;
  if (item.role || !fields(item.star, ["ref", "origin"])) return false;
  const { ref, origin } = item.star;
  return fields(ref, ["scope", "profile_id", "revision"]) && validBusinessId(ref.profile_id)
    && typeof ref.revision === "string" && /^[0-9a-f]{64}$/.test(ref.revision)
    && (ref.scope === "global" ? origin === undefined
      : (ref.scope === "project" || ref.scope === "workspace") && !!origin && validKey(origin, ref.scope === "workspace"));
}

// Construct only after a persistent handshake. This store never receives a
// composer draft, template declaration, confirmation, or connection object.
export function openTurnPresets() {
  const items = new Map<string, TurnPreset>();
  const defaults = new Map<string, string>();
  let warning = "";
  try {
    const raw = localStorage.getItem(key);
    if (raw !== null) {
      const saved = JSON.parse(raw);
      if (!fields(saved, ["items", "defaults"]) || !Array.isArray(saved.items)
        || !saved.defaults || typeof saved.defaults !== "object" || Array.isArray(saved.defaults)) throw new Error();
      const names = new Set<string>();
      for (const item of saved.items) {
        if (!validPreset(item) || items.has(item.id) || names.has(item.name.toLowerCase())) throw new Error();
        items.set(item.id, item);
        names.add(item.name.toLowerCase());
      }
      for (const [project, id] of Object.entries(saved.defaults)) {
        if (!validKey(project) || typeof id !== "string" || !items.has(id)) throw new Error();
        defaults.set(project, id);
      }
    }
  } catch {
    items.clear();
    defaults.clear();
    warning = readError;
  }

  function persist() {
    if (warning === readError) return;
    try {
      const raw = JSON.stringify({ items: [...items.values()], defaults: Object.fromEntries(defaults) });
      localStorage.setItem(key, raw);
      if (localStorage.getItem(key) !== raw) throw new Error();
      warning = "";
    } catch { warning = writeError; }
  }

  return {
    get warning() { return warning; },
    items,
    project(keys: string[]) {
      for (const key of keys) {
        const id = defaults.get(key);
        if (id) return items.get(id);
      }
    },
    setDefault(keys: string[], item?: TurnPreset) {
      if (!validKey(keys[0])) return t("无法保存该项目的标识。", "This project ID can’t be saved.");
      for (const key of keys) defaults.delete(key);
      if (item) defaults.set(keys[0], item.id);
      persist();
    },
    save(item: TurnPreset) {
      if (!validPreset(item)) return t("请使用 1–64 个字符的名称和有效选择，勿包含密钥或凭据。",
        "Use a name of 1–64 characters and valid choices. Keep credentials out of presets.");
      if ([...items.values()].some(other => other.id !== item.id && other.name.toLowerCase() === item.name.toLowerCase())) {
        return t("已有同名组合，请换个名称。", "That preset name is taken. Choose another.");
      }
      items.set(item.id, item);
      persist();
    },
    remove(id: string) {
      items.delete(id);
      for (const [key, value] of defaults) if (value === id) defaults.delete(key);
      persist();
    },
  };
}
