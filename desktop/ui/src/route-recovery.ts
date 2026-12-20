import { t } from "./i18n";
import { readCatalog, type ModelItem } from "./model-candidates";
import { element } from "./turn";

// Directory admission is local. Recheck the exact template or graph again at submission.
export function recoveryModels(host: HTMLElement, current: () => boolean,
  allowed: (item: ModelItem) => boolean | Promise<boolean>, start: (item: ModelItem) => void) {
  const status = element("span", t("正在核对候选模型…", "Checking candidates…"));
  host.replaceChildren(status);
  const active = () => current() && status.parentElement === host;
  async function load() {
    const page = await readCatalog("running", active);
    if (!page || !active()) return;
    for (const row of page.items) {
      if (!active()) return;
      if (!row.model || row.enabled === false || row.capabilities.root.state !== "allowed") continue;
      const item = { ...row, model: row.model, configured: true };
      if (!await allowed(item) || !active()) continue;
      const button = element("button", [item.driver, item.model, t("选用并发送", "Use and send")].join(" · "), "quiet");
      button.title = t("选用该模型并发送", "Send using this model");
      button.onclick = event => {
        if (!active() || event.detail > 1) return;
        host.replaceChildren();
        start(item);
      };
      host.append(button);
      status.textContent = t("本地预检通过，选择模型发送", "Passed local checks. Choose a model to send");
    }
    if (active() && !status.nextElementSibling) status.textContent = t("没有通过本地预检的候选，请重新选择模型。",
      "No candidate passed local checks. Choose another model.");
  }
  void load().catch(() => {
    if (active()) status.textContent = t("未能核对全部候选。请重新选择模型。", "Could not check all candidates. Choose a model again.");
  });
}
