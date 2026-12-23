import { t } from "./i18n";
import { draftFields } from "./settings-draft";
import { element } from "./turn";
import type { OfficialDriver, ProviderMetadata } from "./types";

export function providerMetadata(saved: ProviderMetadata & { id?: string; driver?: OfficialDriver } = {}) {
  const root = element("section", "", "provider-basics");
  const name = element("input");
  name.autocomplete = "off";
  name.placeholder = saved.id ?? t("默认使用实例 ID", "Defaults to the instance ID");
  name.value = saved.display_name ?? "";
  const label = element("label", t("显示名称", "Display name"));
  label.append(name);
  name.defaultValue = name.value;
  root.append(label);

  function toggle(title: string, hint: string, checked: boolean) {
    const row = element("label", "", "provider-toggle");
    const text = element("span", title);
    text.append(element("small", hint));
    const box = element("input");
    box.type = "checkbox";
    box.setAttribute("role", "switch");
    box.checked = box.defaultChecked = checked;
    row.append(text, box);
    root.append(row);
    return box;
  }
  const enabled = toggle(t("启用提供方", "Enable provider"), t("停用后阻止新任务和续接", "Disabling blocks new tasks and resumption"), saved.enabled ?? true);
  enabled.className = "provider-enabled";
  // HTTP has no quota control. An existing usage_access (including false)
  // belongs to the saved declaration and must survive by omission.
  const usage = saved.driver && toggle(t("用量访问", "Usage access"),
    t("读取官方配额与用量", "Read official quotas and usage"), saved.usage_access ?? true);
  if (usage) usage.title = t("允许本机官方程序在启动、定时刷新或手动刷新时查询配额与用量。",
    "Allow the official program to check quotas and usage at startup and during scheduled or manual refreshes.");

  draftFields({ display_name: name, enabled, ...(usage && { usage_access: usage }) });
  function read(): ProviderMetadata {
    const patch: ProviderMetadata = {};
    if (name.value.trim() !== name.defaultValue) patch.display_name = name.value.trim();
    if (!saved.id || enabled.checked !== enabled.defaultChecked) patch.enabled = enabled.checked;
    if (usage && (!saved.id || usage.checked !== usage.defaultChecked)) patch.usage_access = usage.checked;
    return patch;
  }
  return { root, read, enabled, stage(patch = read()) {
    if (patch.display_name !== undefined) name.defaultValue = patch.display_name;
    if (patch.enabled !== undefined) enabled.defaultChecked = patch.enabled;
    if (usage && patch.usage_access !== undefined) usage.defaultChecked = patch.usage_access;
  } };
}
