import { supportsMethod } from "./protocol-helpers";
import { official_cli_update_apply, official_cli_update_preview } from "./bridge";
import { failureCapsule, inspectionFailure } from "./failure";
import { t } from "./i18n";
import { officialProducts } from "./model-presets";
import { rememberOperation } from "./operation-receipts";
import { inspectionProblem } from "./provider-inspection";
import { element } from "./turn";
import type { BridgeError, CLIUpdateItem, Negotiated, OfficialCLIUpdateReport } from "./types";

const states = {
  updatable: t("可更新", "Updatable"), manual_only: t("仅手动更新", "Manual update only"),
  up_to_date: t("已是目标版本", "Up to date"), unsupported: t("不支持更新", "Unsupported"),
  disabled: t("已停用", "Disabled"), updated: t("已更新并验证", "Updated and verified"),
  failed: t("失败", "Failed"), skipped: t("已跳过", "Skipped"), cancelled: t("已取消", "Canceled"),
  unverified: t("结果未验证", "Unverified"),
};
const guidance = {
  none: "",
  confirm_npm: t("确认后通过 npm 全局安装此目标版本。", "Confirm to install this target version globally with npm."),
  official_installer: t("请使用官方安装程序手动更新，再检查本机版本。", "Update with the official installer, then check the local version."),
  desktop_updater: t("请使用该产品桌面应用内的更新功能。", "Use the product’s desktop updater."),
  review_settings: t("请核对安装路径、固定版本及共享此安装的连接。", "Review the path, pinned version and connections sharing this installation."),
  check_again: t("请重新检查已安装版本。", "Check the installed version again."),
  wait_until_idle: t("请等待使用该安装的任务结束，再重新预览。", "Wait for tasks using this installation to finish, then preview again."),
};
const unknown = t("未知", "Unknown");
const source = { npm: "npm", desktop: t("桌面应用", "Desktop app"), configured: t("配置路径", "Configured path"), path: "PATH", unknown };

function installation(item: CLIUpdateItem, receipt: boolean) {
  const card = element("section", "", "provider-card");
  const top = element("div", "", "line");
  const product = item.product === "acp" ? "ACP" : officialProducts[item.product];
  top.append(element("strong", product + " · " + source[item.source]), element("strong", states[item.state]));
  card.append(top, element("p", t("当前版本 ", "Current ") + (item.version || unknown)
    + t(" → 目标版本 ", " → Target ") + (item.target_version || t("未指定", "Unspecified"))),
    element("p", t("共享安装的实例 · ", "Shared by · ") + item.provider_ids.join(", ")));
  if (receipt) card.append(element("p", t("执行后版本 · ", "Installed after update · ") + (item.after_version || unknown)));
  const next = guidance[item.guidance];
  if (next) card.append(element("p", next, "setup-hint"));
  if (item.failure) card.append(failureCapsule(item.failure, "diagnostics"));
  const more = element("details");
  more.append(element("summary", t("版本验证与原因", "Verification and reason")),
    element("p", [item.reason, "SHA-256 · " + item.sha256, item.after_sha256 && "→ " + item.after_sha256].filter(Boolean).join(" ")));
  card.append(more);
  return card;
}

function rememberInstallation(item: CLIUpdateItem, request?: string) {
  const product = item.product === "acp" ? "ACP" : officialProducts[item.product];
  rememberOperation([t("官方 CLI 更新", "Official CLI update"), product, item.provider_ids.join(", "), item.target_version].join(" · "),
    t("结果未确认。请在设置中核对这些实例的已安装版本，勿重复更新。",
      "Outcome unknown. Check the installed version for these instances in Settings. Do not repeat the update."), request);
}

// The dialog owns the confirmation. An expired editor must still account for
// the original receipt without publishing into a different provider's detail.
export function previewUpdates(ack: Negotiated, expected_revision: string, provider: string | undefined,
  current: () => boolean, publish: (report: OfficialCLIUpdateReport, receipt: boolean) => void) {
  const dialog = element("dialog", "", "provider-dialog");
  const heading = element("h2", t("预览官方 CLI 更新", "Preview official CLI updates"));
  dialog.setAttribute("aria-label", heading.textContent);
  const message = element("p", t("正在检查安装来源和共享实例…", "Checking installations and shared instances…"));
  message.setAttribute("role", "status");
  const list = element("div", "", "provider-reports");
  const actions = element("div", "", "model-actions");
  const close = element("button", t("取消", "Cancel"), "model-back");
  const confirm = element("button", t("确认更新", "Confirm update"), "danger");
  confirm.hidden = true;
  close.autofocus = true;
  actions.append(close, confirm);
  dialog.append(heading, message, list, actions);
  document.getElementById("settings-panel")!.append(dialog);
  const controller = new AbortController();
  const active = () => dialog.open && current();
  const call = { ack, signal: controller.signal, current: active };
  let applying = false;
  let settled = false;
  function finish() {
    applying = false;
    settled = true;
    confirm.hidden = true;
    close.disabled = false;
    close.textContent = t("关闭", "Close");
    close.focus();
  }
  function cancel() {
    controller.abort();
    if (!applying) return dialog.close();
    close.disabled = true;
    message.textContent = t("已请求取消。正在等待执行回执…", "Cancellation requested. Waiting for the update receipt…");
  }
  close.onclick = cancel;
  dialog.oncancel = event => { event.preventDefault(); cancel(); };
  dialog.onclose = () => dialog.remove();
  dialog.showModal();

  function show(report: OfficialCLIUpdateReport, receipt: boolean) {
    list.replaceChildren(...report.items.map(item => installation(item, receipt)));
    list.scrollTop = 0;
    publish(report, receipt);
    const count = report.items.filter(item => item.state === "updatable").length;
    message.textContent = report.platform + " · " + (receipt ? t("执行结果按安装列出。", "Results by installation.")
      : !report.items.length ? t("没有已启用的官方实例。", "No enabled official instances.")
      : !count ? t("没有可直接更新的安装。", "No installations eligible for automatic update.")
      : !supportsMethod(ack, "official_cli_update_apply") ? t("本次连接仅可预览。", "Preview only on this connection.")
      : t(`仅更新标为可更新的 ${count} 个安装，影响下列共享实例。`, `Update only the ${count} eligible installations. All listed instances sharing them will be affected.`));
    if (receipt || !count || !supportsMethod(ack, "official_cli_update_apply")) finish();
    else confirm.hidden = false;
  }
  function failed(error: unknown, unresolved = false) {
    const failure = inspectionFailure(error);
    message.textContent = unresolved ? t("更新结果未知。请重新检查已安装版本，切勿重复执行。不会自动重试。",
      "Update outcome unknown. Check the installed version again before taking further action. No automatic retry.")
      : inspectionProblem(error);
    message.className = "warning";
    if (unresolved) list.prepend(element("p", inspectionProblem(error)));
    if (failure) list.prepend(failureCapsule(failure, "diagnostics"));
    list.scrollTop = 0;
    finish();
  }
  async function preview() {
    try {
      const plan = await official_cli_update_preview({ ...call, params: { expected_revision, ...(provider && { provider_id: provider }) } });
      if (!active() || controller.signal.aborted) return;
      show(plan, false);
      confirm.onclick = async event => {
        if (!event.isTrusted || event.detail > 1 || !active() || applying || confirm.hidden || controller.signal.aborted) return;
        applying = true;
        confirm.hidden = true;
        close.focus();
        heading.textContent = t("官方 CLI 更新结果", "Official CLI update results");
        message.textContent = t("正在更新，请等待执行回执…", "Updating. Waiting for the receipt…");
        list.replaceChildren();
        const submitted = plan.items.filter(item => item.state === "updatable");
        let report: OfficialCLIUpdateReport;
        try {
          report = await official_cli_update_apply({ ...call, params: { expected_revision, plan_id: plan.plan_id } });
          if (report.provider_id !== plan.provider_id) throw { code: "run_unresolved" };
        } catch (error) {
          const { code, request_id } = error as BridgeError;
          const unresolved = code === "run_unresolved" || !!request_id && ["invalid_result", "response_invalid", "receipt_too_large"].includes(code);
          if (unresolved) {
            for (const item of submitted) rememberInstallation(item, request_id);
          }
          if (!active()) return dialog.close();
          return failed(error, unresolved);
        }
        const results = new Map(report.items.map(item => [item.installation_key, item]));
        let mismatch = false;
        for (const item of submitted) {
          const result = results.get(item.installation_key);
          if (!result || result.target_version !== item.target_version || result.product !== item.product
              || result.provider_ids.join(",") !== item.provider_ids.join(",")) {
            mismatch = true;
            rememberInstallation(item);
          } else if (result.state === "unverified") rememberInstallation(item);
        }
        if (!active()) return dialog.close();
        if (mismatch) return failed({ code: "invalid_result" }, true);
        show(report, true);
      };
    } catch (error) {
      if (active() && !controller.signal.aborted) failed(error);
    }
  }
  void preview();
  return () => {
    if (!dialog.open || settled) return;
    // Cancellation may precede dispatch. Only the original promise can tell.
    cancel();
  };
}
