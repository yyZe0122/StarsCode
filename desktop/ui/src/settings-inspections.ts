import { supportsMethod, validMainConnection } from "./protocol-helpers";
import { t, locale } from "./i18n";
import { invalid } from "./first-setup";
import { createMetadataRefresh, createOfficialCLICheck, metadataRefreshReceipts } from "./inspection-updates";
import { input } from "./provider-editor";
import { readCatalog } from "./model-candidates";
import { instanceChoice } from "./settings-choices";
import { createHttpModels, createProviderInspection, type ProviderInspectionOptions } from "./provider-inspection";
import { element } from "./turn";
import type { Capability, Negotiated } from "./types";

type Target = Omit<ProviderInspectionOptions, "ack" | "current">;
type Saved = Target & { expected_revision: string };
export type { HttpModelChange } from "./provider-inspection";

export function createSettingsInspections() {
  const root = element("div", "", "settings-inspections");
  // An unresolved refresh can arrive after its controls have been removed.
  document.getElementById("setup-form")!.before(metadataRefreshReceipts);
  document.getElementById("provider-models")!.after(root);
  const targets = element("div", "", "inspection-targets");
  const clearTarget: (() => void)[] = [];
  let clearRefresh: (() => void) | undefined;

  function resetTarget() {
    for (const close of clearTarget.splice(0)) close();
    targets.replaceChildren();
  }

  function invalidate() {
    resetTarget();
    clearRefresh?.();
  }

  function dispose() {
    invalidate();
    clearRefresh = undefined;
    root.replaceChildren();
  }

  function show(ack: Negotiated, current: () => boolean, saved?: Saved) {
    if (!validMainConnection(ack)) return;
    const has = (capability: Capability) => ack.capabilities.includes(capability);
    const probe = supportsMethod(ack, "provider_probe");
    const discover = supportsMethod(ack, "provider_models_discover");
    const checks = probe || discover;
    const actions = probe && discover ? t("实例检查与模型发现", "Instance checks and model discovery")
      : probe ? t("实例检查", "Instance checks") : t("模型发现", "Model discovery");
    const cli = supportsMethod(ack, "official_cli_check");

    function fold(parent: HTMLElement, title: string, create: typeof createMetadataRefresh) {
      const details = element("details");
      details.append(element("summary", title));
      parent.append(details);
      let panel: ReturnType<typeof createMetadataRefresh> | undefined;
      const close = () => {
        panel?.dispose();
        panel = undefined;
      };
      const active = () => details.open && details.isConnected && current();
      details.ontoggle = () => {
        close();
        if (!active()) return;
        panel = create({ ack, current: active });
        details.append(panel.element);
      };
      return () => {
        details.open = false;
        close();
      };
    }

    function select(target: Target) {
      resetTarget();
      if (target.provider?.acp_profile === "local-command") return;
      if (target.provider) {
        if (target.provider.options && target.expected_revision) {
          const models = createHttpModels({ ack, current, ...target, provider: target.provider, expected_revision: target.expected_revision });
          (target.ui?.catalog ?? targets).append(models.element);
          clearTarget.push(models.dispose);
        }
        const panel = createProviderInspection({ ack, current, ...target });
        const details = element("details");
        details.hidden = panel.element.hidden;
        details.append(element("summary", target.provider.driver ? t("本机诊断", "Local diagnostics") : t("实例诊断", "Instance diagnostics")), panel.element);
        (target.ui?.advanced ?? targets).append(details);
        clearTarget.push(() => { panel.dispose(); details.remove(); });
      } else if (has("profiles")) {
        targets.append(element("p", t("已保存的配置无效，请修复后再发现模型。", "Repair invalid saved settings before discovering models."), "setup-hint"));
      } else if (checks) clearTarget.push(fold(targets, actions, options => createProviderInspection({ ...options, ...target })));
      if (cli && !saved) {
        clearTarget.push(fold(targets, t("官方 CLI 版本", "Official CLI version"), options => createOfficialCLICheck({ ...options, ...target })));
      }
    }

    if (checks || cli || saved) {
      const items: string[] = [];
      if (probe) items.push(t("检查实例", "check the instance"));
      if (discover) items.push(t("发现 HTTP 模型", "discover HTTP models"));
      if (cli) items.push(t("查看官方 CLI 版本", "view the official CLI version"));
      const names = new Intl.ListFormat(locale).format(items);
      if (has("profiles")) {
        if (saved) select(saved);
      } else {
        const row = element("div", "", "line");
        const id = input("", t("已保存的实例 ID", "Saved instance ID"));
        id.setAttribute("aria-label", t("已保存的实例 ID", "Saved instance ID"));
        const choose = element("button", t("选择实例", "Select instance"));
        choose.type = "button";
        id.oninput = () => {
          id.setCustomValidity("");
          resetTarget();
        };
        function chooseTarget() {
          if (!current()) return;
          const provider_id = id.value;
          if (!provider_id || provider_id.trim() !== provider_id || /[\/\p{Cc}]/u.test(provider_id)) {
            return invalid(id, t("请填写已保存的实例 ID，不含斜线、控制字符或首尾空格。",
              "Enter a saved instance ID without slashes, control characters or surrounding spaces."));
          }
          select({ provider_id });
          targets.querySelector("summary")!.focus();
        }
        choose.onclick = chooseTarget;
        id.onkeydown = event => {
          if (event.key === "Enter" && !event.repeat && !event.isComposing) chooseTarget();
        };
        const manual = element("details");
        manual.append(element("summary", t("按实例 ID 检查", "Check by instance ID")), id, choose);
        if (has("profiles")) {
          const picker = instanceChoice(t("选择已保存的连接", "Choose a saved connection"), current,
            live => readCatalog("saved", live), value => {
              id.value = value;
              id.setCustomValidity("");
              chooseTarget();
            });
          row.append(picker.root);
        } else manual.open = true;
        row.append(manual);
        const note = !items.length ? t("结果仅供查看。", "Results are read-only.")
          : locale === "zh-CN" ? `选择已保存的实例后，可${names}。结果仅供查看。`
          : `Select a saved instance to ${names}. Results are read-only.`;
        root.append(element("p", note, "setup-hint"), row);
      }
      if (!saved?.ui) root.append(targets);
    }
    if (!saved && supportsMethod(ack, "model_metadata_refresh")) clearRefresh = fold(root, t("公共模型限额", "Public model limits"), createMetadataRefresh);
  }

  return { show, invalidate, dispose };
}
