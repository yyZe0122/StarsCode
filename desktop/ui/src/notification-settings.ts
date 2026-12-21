import { t } from "./i18n";
import { element } from "./turn";
import type { Mode } from "./types";
import "./notification-settings.css";

const key = "starscode.notifications";
export type NotificationPreferences = { finished: boolean; attention: boolean };

function load(): NotificationPreferences {
  try {
    const data = JSON.parse(localStorage.getItem(key) ?? "null");
    if (typeof data?.finished === "boolean" && typeof data.attention === "boolean" && Object.keys(data).length === 2) {
      return { finished: data.finished, attention: data.attention };
    }
  } catch {
    // No opt-in can be inferred from unreadable preferences.
  }
  return { finished: false, attention: false };
}

export function createNotificationSettings(changed: (next: NotificationPreferences) => void) {
  const group = element("fieldset");
  group.id = "notification-settings";
  group.disabled = true;
  group.append(element("legend", t("Windows 桌面通知", "Windows desktop notifications")));
  function option(name: string) {
    const label = element("label");
    const input = element("input");
    input.type = "checkbox";
    input.setAttribute("role", "switch");
    label.append(input, name);
    group.append(label);
    return input;
  }
  const finished = option(t("任务结束", "Task finished"));
  const attention = option(t("需要处理", "Needs attention"));
  const hint = element("p", t("连接后可设置通知。", "Connect to set up notifications."));
  hint.id = "notification-hint";
  hint.setAttribute("role", "status");
  group.setAttribute("aria-describedby", hint.id);
  group.append(hint);
  const values: Partial<Record<Mode, NotificationPreferences>> = {};
  let mode: Mode;
  let failed = false;

  function describe() {
    const scope = t("仅在窗口打开且已连接时，提醒已发现的后台任务。Windows 可能会静默通知。",
      "Alerts cover known background tasks while this window is open and connected. Windows may silence them.");
    const storage = mode === "ephemeral" ? t("临时模式下仅本窗口有效。", "Temporary settings apply only to this window.")
      : failed ? t("保存失败，通知设置仅本窗口有效。", "Couldn’t save notification settings. Changes apply only to this window.") : "";
    hint.textContent = [scope, storage].filter(Boolean).join(" ");
  }

  group.onchange = event => {
    // Appearance has a separate autosave handler, including in temporary mode.
    event.stopPropagation();
    if (group.disabled) return;
    const value = { finished: finished.checked, attention: attention.checked };
    values[mode] = value;
    if (mode === "persistent") {
      try {
        localStorage.setItem(key, JSON.stringify(value));
        if (localStorage.getItem(key) !== JSON.stringify(value)) throw new Error();
        failed = false;
      } catch {
        failed = true;
      }
    }
    describe();
    changed(value);
  };

  return { group, select(next: Mode) {
    if (mode === next) return;
    mode = next;
    const value = values[mode] ??= mode === "persistent" ? load() : { finished: false, attention: false };
    finished.checked = value.finished;
    attention.checked = value.attention;
    group.disabled = false;
    describe();
    changed(value);
  } };
}
