import { invalid } from "./first-setup";
import { createMetadataRefresh, createOfficialCLICheck, metadataRefreshReceipts } from "./inspection-updates";
import { canDiscover } from "./official-discovery";
import { input } from "./provider-editor";
import { createProviderInspection, type ProviderInspectionOptions } from "./provider-inspection";
import { element } from "./turn";
import type { Capability, Negotiated } from "./types";

type Target = Omit<ProviderInspectionOptions, "ack" | "current">;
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
    const actions = [probe && "实例检查", discover && "模型发现"].filter(Boolean).join("与");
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
      if (target.provider) {
        const panel = createProviderInspection({ ack, current, ...target });
        targets.append(panel.element);
        clearTarget.push(panel.dispose);
      } else if (actions) clearTarget.push(fold(targets, actions, options => createProviderInspection({ ...options, ...target })));
      if (cli && (!saved || saved.official)) {
        clearTarget.push(fold(targets, "官方 CLI 版本", options => createOfficialCLICheck({ ...options, ...target })));
      }
    }

    if (actions || cli || saved?.provider || canDiscover(ack)) {
      const names = [probe && "检查实例", discover && "发现 HTTP 模型", cli && "查看官方 CLI 版本"].filter(Boolean).join("、");
      if (has("config_manage")) {
        hint.textContent = (names ? "打开已保存的实例后，可" + names + "。" : "") +
          (discover ? "打开已配置凭据的预置 HTTP 实例时，将自动查询该账号的模型列表。" : "") +
          (canDiscover(ack) ? "打开支持查询的本机官方实例时，将通过已保存的程序获取模型，可能联网。" : "");
        hint.hidden = false;
        if (saved) select(saved);
      } else {
        const row = element("div", "", "line");
        const id = input("", "已保存的实例 ID");
        id.setAttribute("aria-label", "已保存的实例 ID");
        const choose = element("button", "选择实例");
        choose.type = "button";
        id.oninput = () => {
          id.setCustomValidity("");
          resetTarget();
        };
        function chooseTarget() {
          if (!current()) return;
          const provider_id = id.value;
          if (!provider_id || provider_id.trim() !== provider_id || /[\/\p{Cc}]/u.test(provider_id)) {
            return invalid(id, "请填写已保存的实例 ID，不含斜线、控制字符或首尾空格。");
          }
          select({ provider_id });
          targets.querySelector("summary")!.focus();
        }
        choose.onclick = chooseTarget;
        id.onkeydown = event => {
          if (event.key === "Enter" && !event.repeat && !event.isComposing) chooseTarget();
        };
        row.append(id, choose);
        root.append(element("p", "选择已保存的实例后，可" + names + "。结果仅供查看。", "setup-hint"), row);
      }
      root.append(targets);
    }
    if (has("model_metadata_refresh")) clearRefresh = fold(root, "公共模型限额", createMetadataRefresh);
  }

  return { show, invalidate, dispose };
}
