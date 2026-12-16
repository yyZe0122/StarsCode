import { t, locale } from "./i18n";
import { invalid } from "./first-setup";
import { createMetadataRefresh, createOfficialCLICheck, metadataRefreshReceipts } from "./inspection-updates";
import { canDiscover } from "./official-discovery";
import { input } from "./provider-editor";
import { readCatalog } from "./model-candidates";
import { instanceChoice } from "./settings-choices";
import { createProviderInspection, type ProviderInspectionOptions } from "./provider-inspection";
import { element } from "./turn";
import type { Capability, Negotiated, OfficialCLICheckReport } from "./types";

type Target = Omit<ProviderInspectionOptions, "ack" | "current"> & { version?: (report?: OfficialCLICheckReport) => void };
type Saved = Target & { expected_revision: string; official: boolean };

export function createSettingsInspections(overview: HTMLElement, directory: HTMLFieldSetElement) {
  const root = element("div", "", "settings-inspections");
  const hint = element("p", "", "setup-hint");
  directory.querySelector("legend")!.after(hint);
  // An unresolved refresh can arrive after its controls have been removed.
  document.getElementById("setup-form")!.before(metadataRefreshReceipts);
  overview.before(root);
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
    hint.hidden = true;
  }

  function show(ack: Negotiated, current: () => boolean, saved?: Saved) {
    if (ack.major !== 1 || ack.minor !== 7) return;
    const has = (capability: Capability) => ack.capabilities.includes(capability);
    const probe = has("provider_probe");
    const discover = has("provider_models_discover");
    const checks = probe || discover;
    const actions = probe && discover ? t("实例检查与模型发现", "Instance checks and model discovery")
      : probe ? t("实例检查", "Instance checks") : t("模型发现", "Model discovery");
    const cli = has("official_cli_check");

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
        const panel = createProviderInspection({ ack, current, ...target });
        targets.append(panel.element);
        clearTarget.push(panel.dispose);
      } else if (checks) clearTarget.push(fold(targets, actions, options => createProviderInspection({ ...options, ...target })));
      if (cli && (!saved || saved.official)) {
        clearTarget.push(fold(targets, t("官方 CLI 版本", "Official CLI version"), options => createOfficialCLICheck({ ...options, ...target })));
      }
    }

    if (checks || cli || saved?.provider || canDiscover(ack)) {
      const items: string[] = [];
      if (probe) items.push(t("检查实例", "check the instance"));
      if (discover) items.push(t("发现 HTTP 模型", "discover HTTP models"));
      if (cli) items.push(t("查看官方 CLI 版本", "view the official CLI version"));
      const names = new Intl.ListFormat(locale).format(items);
      if (has("config_manage")) {
        hint.textContent = [
          items.length > 0 && (locale === "zh-CN" ? `打开已保存的实例后，可${names}。` : `Open a saved instance to ${names}.`),
          discover && t("打开已配置凭据的预置 HTTP 实例时，将自动查询该账号的模型列表。",
            "Opening a preset HTTP instance with credentials automatically queries its account’s model list."),
          canDiscover(ack) && t("打开支持查询的内置本机程序时会获取模型，可能联网。",
            "Opening supported built-in local connections retrieves models and may use the network."),
          has("acp_local_command") && t("其他 ACP 程序仅在你手动检查时启动。", "Other ACP programs start only on explicit checks here."),
        ].filter(Boolean).join(t("", " "));
        hint.hidden = false;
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
        if (has("config_catalog")) {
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
      root.append(targets);
    }
    if (has("model_metadata_refresh")) clearRefresh = fold(root, t("公共模型限额", "Public model limits"), createMetadataRefresh);
  }

  return { show, invalidate, dispose };
}
