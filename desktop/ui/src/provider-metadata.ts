import { t } from "./i18n";
import { element } from "./turn";
import type { ProviderMetadata } from "./types";

export function providerMetadata(saved: ProviderMetadata & { id?: string } = {}) {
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
  const usage = toggle(t("用量访问", "Usage access"), t("读取官方配额与用量", "Read official quotas and usage"), saved.usage_access ?? true);
  usage.title = t("打开配额或会话状态时，允许本机官方程序查询。", "Allow the official program to query usage when you open quotas or session status.");

  function read(): ProviderMetadata {
    const patch: ProviderMetadata = {};
    if (name.value.trim() !== name.defaultValue) patch.display_name = name.value.trim();
    if (!saved.id || enabled.checked !== enabled.defaultChecked) patch.enabled = enabled.checked;
    if (!saved.id || usage.checked !== usage.defaultChecked) patch.usage_access = usage.checked;
    return patch;
  }
  return { root, read, stage() {
    name.defaultValue = name.value.trim();
    enabled.defaultChecked = enabled.checked;
    usage.defaultChecked = usage.checked;
  } };
}
