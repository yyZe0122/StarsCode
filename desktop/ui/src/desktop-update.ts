import { Channel } from "@tauri-apps/api/core";
import { desktop_update, writesInProgress, type UpdateEvent, type UpdateMode, type UpdateOffer } from "./bridge";
import { checkpoint, editsIdle, freeze, isFrozen, resume } from "./edit-queue";
import { locale, t } from "./i18n";
import { syncUpdateCatalog } from "./inspection-updates";
import { operationCheckpoint } from "./operation-receipts";
import { iconButton } from "./star-icons";
import { element } from "./turn";
import { createUpdateReminder } from "./update-reminder";
import { percent } from "./usage-display";
import type { UpdateBlocker, UpdateTarget } from "./update-target";
import type { ThreadSession } from "./session";
import type { ConnectionState } from "./types";
import "./desktop-update.css";

type Checkpoint = { generation: number; blockers: UpdateBlocker[] };
type Workbench = {
  idle(): boolean;
  toWorkbench(run: () => void): void;
  locate(target: UpdateTarget): boolean;
};
type Transfer = {
  ticket: string;
  downloading: boolean;
  bytes?: Extract<UpdateEvent, { kind: "downloading" }>;
  cancelling?: boolean;
};
type Attempt = {
  generation: number;
  edits: number;
  drafts: number;
  operations: number;
  ticket: string;
  stage: "prepare" | "commit" | "cancel";
};

const phases = {
  verifying: t("正在核对发布签名、版本与清单…", "Checking the release signature, version and checksums…"),
  starting: t("正在准备安装…", "Preparing to install…"),
  waiting: t("等待 Core 安全退出。仅本窗连接且配对、空闲核实通过时可快速退出，否则需连续空闲 60 秒。请关闭其他客户端，最多等待 90 秒。",
    "Waiting for Core to exit. A verified, idle Core can exit immediately on its last connection. Otherwise it needs 60 idle seconds. Close other clients. The update waits up to 90 seconds."),
};
const unavailable = {
  build: t("此版本不支持应用内更新。请安装正式版。", "This build can’t update in the app. Install a stable release."),
  installation: t("无法确认正式安装。请以普通用户从原安装位置启动。", "Can’t verify this installation. Launch the installed app as a standard user."),
  peer: t("当前 Core 与桌面版不配套。请关闭其他客户端后重新启动。", "The connected Core doesn’t match this app. Close other clients and restart."),
  environment: t("无法核实启动环境。请从原入口重新启动。", "Can’t verify the launch environment. Restart from the original entry point."),
  storage: t("无法读写更新设置或缓存。请检查本机存储和权限。", "Can’t access update settings or the cache. Check local storage and permissions."),
};
const hints = {
  auto_download: t("每小时检查并后台下载。确认后才安装。", "Checks hourly and downloads in the background. Installation requires confirmation."),
  check_only: t("每小时检查。由你选择何时下载。", "Checks hourly. You choose when to download."),
  manual: t("只在点击“立即检查”时检查。", "Only checks when you select Check now."),
};
const failures = {
  network: t("无法获取更新。请检查网络连接后重试。", "Couldn’t fetch the update. Check your connection and try again."),
  rate_limited: t("更新检查受限。请稍后再试。", "Update checks are rate limited. Try again later."),
  signature: t("发布签名无法验证，已停止更新。请等待有效的正式版。", "Release signature verification failed. Wait for a verified release."),
  package: t("安装包或清单校验失败，已停止更新。请等待下次检查。", "Installer or checksum verification failed. Wait for the next check."),
  changed: t("版本、安装位置或连接已变化。请等待重新检查。", "The release, installation or connection changed. Wait for a new check."),
  installation: t("安装准备失败。请检查安装目录和 WebView2，必要时手工修复整包。",
    "Installation preparation failed. Check the installation and WebView2. Repair the desktop package manually if needed."),
  busy: t("程序仍在使用。请等待任务结束并关闭其他客户端，再试一次。",
    "The app is still in use. Wait for tasks to finish and close other clients before trying again."),
  storage: unavailable.storage,
  environment: unavailable.environment,
  check_timeout: t("检查发布或清单超时。请检查网络后重试。", "Release or checksum check timed out. Check your connection and try again."),
  download_timeout: t("下载安装包超时。请检查网络后重试。", "Installer download timed out. Check your connection and try again."),
  setup_timeout: t("安装程序启动超时。请检查系统提示后重试。", "Installer startup timed out. Check for system prompts and try again."),
  ready_timeout: t("等待窗口确认退出超时。请重新确认安装。", "Timed out waiting for the window to confirm exit. Confirm installation again."),
  core_timeout: t("等待 Core 退出超时。请关闭其他客户端，确认任务已结束后重试。", "Timed out waiting for Core to exit. Close other clients and check that tasks have finished before retrying."),
  cancelled: t("已取消更新。", "Update cancelled."),
};
const disconnected = t("连接已变化，更新已停止。请重新连接后再试。", "Connection changed. Update stopped. Reconnect and try again.");
const changed = t("准备安装期间编辑或会话已变化。请核对后重新确认安装。",
  "Edits changed or you switched conversations during setup. Review your work and confirm installation again.");
const layerOpen = t("请先处理其他对话框或关闭弹出面板。", "Finish the other dialog or close the open popover first.");
const checking = t("正在检查更新…", "Checking for updates…");
const cancelling = t("正在取消更新…", "Cancelling update…");
const paused = t("更新已暂停。请处理以下事项后再试。", "Update paused. Resolve the following items before trying again.");
const destinations = {
  conversation: t("前往对话", "Open conversation"),
  progress: t("查看群星进度", "Open workflow progress"),
  receipts: t("通知与回执", "Notifications and receipts"),
  drafts: t("查看编辑草稿", "Open edit drafts"),
  archive: t("查看归档", "Open archive"),
  providers: t("查看提供方", "Open providers"),
};
const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: "medium", timeStyle: "short" });

function rejection(error: unknown) {
  switch (error) {
    case "not_connected": return disconnected;
    case "rate_limited": return failures.rate_limited;
    case "busy": return t("另一项更新操作正在进行，请稍后重试。", "Another update action is in progress. Try again shortly.");
    default: return failures.changed;
  }
}

function transferStatus(transfer: Transfer) {
  if (transfer.cancelling) return { phase: cancelling };
  if (!transfer.downloading) return { phase: checking };
  const { bytes } = transfer;
  if (!bytes) return { phase: t("正在准备下载…", "Preparing download…") };
  const { received, total } = bytes;
  if (!Number.isSafeInteger(total) || total <= 0 || !Number.isSafeInteger(received) || received < 0 || received > total) {
    return { phase: t("正在下载，进度未知", "Downloading · Progress unknown") };
  }
  const complete = received === total;
  const phase = complete ? t("下载完成，正在校验安装包…", "Download complete. Verifying the installer…") : t("正在下载", "Downloading");
  const size = (n: number) => (n / 1048576).toLocaleString(locale, { maximumFractionDigits: 2 });
  const done = size(received), full = size(total);
  // Don't let rounding turn a partial download into an empty or full one.
  const amount = total < 1048576 || received > 0 && done === "0" || received < total && done === full
    ? received.toLocaleString(locale) + " / " + total.toLocaleString(locale) + t(" 字节", " bytes")
    : done + " / " + full + " MiB";
  const count = percent(BigInt(received), BigInt(total)) + " · " + amount;
  return { phase, bytes, text: complete ? count + " · " + phase : phase + " " + count };
}

export function createDesktopUpdate(session: ThreadSession, drafts: () => Checkpoint, workbench: Workbench) {
  const byId = (id: string) => document.getElementById(id)!;
  const open = iconButton(byId("open-update") as HTMLButtonElement, "download", t("有新版可用，查看更新", "Update available. View details"));
  const dialog = byId("desktop-update") as HTMLDialogElement;
  const close = iconButton(byId("close-update") as HTMLButtonElement, "close", t("关闭", "Close"));
  const install = byId("install-update") as HTMLButtonElement;
  const download = byId("download-update") as HTMLButtonElement;
  const cancel = byId("cancel-update") as HTMLButtonElement;
  const mode = byId("about-update-mode") as HTMLSelectElement;
  const check = byId("about-update-check") as HTMLButtonElement;
  const details = byId("about-update-details") as HTMLButtonElement;
  details.dataset.visualHint = "";
  const cancelAbout = byId("about-update-cancel") as HTMLButtonElement;
  const aboutStatus = byId("about-update-status");
  const catalogStatus = byId("about-catalog-status");
  const status = byId("update-status");
  const problem = byId("update-problem");
  let owner: ConnectionState | undefined;
  let channel: Channel<UpdateEvent> | undefined;
  let state: Extract<UpdateEvent, { kind: "state" }> | undefined;
  let setting: UpdateMode | undefined;
  let requested = false;
  let currentVersion = false;
  let retryTimer: number | undefined;
  let transfer: Transfer | undefined;
  let catalog: { ticket: string; controller: AbortController } | undefined;
  let offer: UpdateOffer | undefined;
  let attempt: Attempt | undefined;
  const consumed = new Set<string>();
  let issue = "";
  let blockers: UpdateBlocker[] = [];
  let blockedOwner: ConnectionState | undefined;
  let progress = "";
  let recovering = false;
  let discoveryFailed = false;

  const reminder = createUpdateReminder(() => owner === session.connection && !dialog.open && !otherLayerOpen()
    && !writesInProgress().length && editsIdle() && !operationCheckpoint().blockers.length && workbench.idle(), show);

  function limited() {
    return !!state?.retry_at && Date.parse(state.retry_at) > Date.now();
  }

  function availability() {
    if (owner?.status !== "connected") return t("请连接本机 Core 后检查更新。", "Connect to the local Core to check for updates.");
    if (owner.negotiated.mode !== "persistent") return t("临时模式下无法更新。", "Updates are unavailable in ephemeral mode.");
    if (state?.unavailable) return unavailable[state.unavailable];
    if (limited()) return t("请求受限，请在以下时间后重试 · ", "Rate limited. Retry after ") + dateTime.format(new Date(state!.retry_at!));
    if (!state && !issue) return t("正在确认更新资格…", "Checking update eligibility…");
    return "";
  }

  function blockText({ location, reason }: UpdateBlocker) {
    return location + " · " + reason;
  }

  function blockRow(block: UpdateBlocker) {
    const row = element("div", blockText(block), "update-blocker");
    const { target } = block;
    if (!target) return row;
    const locate = element("button", destinations[target.kind]);
    locate.setAttribute("aria-label", locate.textContent + " · " + block.location);
    locate.disabled = !!attempt;
    locate.onclick = event => {
      if (!event.isTrusted || event.detail > 1 || attempt || !dialog.open || !blockers.includes(block)) return;
      if (blockedOwner === session.connection && !otherLayerOpen()) {
        dialog.close();
        if (workbench.locate(target)) return;
      }
      issue = t("位置或模式已变化，请按下方提示在原模式手动查找项目或回执。", "Location changed. Find the original project or receipt manually in its original mode.");
      if (!otherLayerOpen()) show();
      else render();
    };
    row.append(locate);
    return row;
  }

  function render() {
    const reason = availability();
    const busy = !!(attempt || requested || transfer);
    const disabled = !state?.lease || !!setting || busy || limited();
    const verified = offer?.kind === "available";
    const transferView = transfer && transferStatus(transfer);
    const activity = transferView?.phase ?? (requested ? checking : progress);
    const headline = activity || (offer ? verified
      ? t(offer.latest + " 已校验，可安装。", offer.latest + " verified and ready to install.")
      : t("发现新版本 " + offer.latest, "Update available · " + offer.latest)
      : currentVersion ? t("已是最新版本。", "You’re up to date.") : "");
    const checked = state?.checked_at ? dateTime.format(new Date(state.checked_at)) : state?.lease ? t("尚未检查", "Never") : "—";
    byId("about-update-checked").textContent = t("上次成功检查 · ", "Last successful check · ") + checked;
    mode.value = setting ?? state?.mode ?? "";
    mode.disabled = !state?.lease || !!attempt || requested || !!setting || !!transfer?.cancelling;
    byId("about-update-hint").textContent = setting ? t("正在保存更新方式…", "Saving update mode…") : state?.mode ? hints[state.mode] : "";
    check.disabled = disabled;
    details.hidden = !offer && !activity && !issue;
    const summary = [reason, issue !== reason && issue, headline].filter(Boolean).join("\n")
      || t("可以检查更新。", "Ready to check for updates.");
    if (aboutStatus.textContent !== summary) aboutStatus.textContent = summary;
    aboutStatus.classList.toggle("warning", !!issue || !!state?.unavailable || limited());
    open.hidden = !offer && !transfer?.downloading;
    byId("update-details").hidden = !offer;
    close.hidden = isFrozen();
    install.hidden = !verified || busy;
    download.hidden = offer?.kind !== "found" || busy;
    download.disabled = install.disabled = disabled;
    cancel.hidden = cancelAbout.hidden = !attempt && !transfer;
    cancel.disabled = cancelAbout.disabled = attempt?.stage === "cancel" || !!transfer?.cancelling;
    const bytes = transferView?.bytes;
    const downloadText = transferView?.text ?? "";
    details.title = aboutStatus.title = downloadText;
    if (downloadText) details.setAttribute("aria-description", downloadText);
    else details.removeAttribute("aria-description");
    for (const id of ["about-update-progress", "update-download-progress"]) {
      const bar = byId(id) as HTMLProgressElement;
      bar.hidden = !bytes;
      bar.title = downloadText;
      if (bytes) {
        bar.max = bytes.total;
        bar.value = bytes.received;
        bar.setAttribute("aria-valuetext", downloadText);
      } else {
        bar.removeAttribute("max");
        bar.removeAttribute("value");
        bar.removeAttribute("aria-valuetext");
      }
    }
    const text = [issue, downloadText || activity, !offer && !activity && !issue && (reason || headline)].filter(Boolean).join("\n");
    status.hidden = !text;
    status.classList.toggle("warning", !!issue);
    status.textContent = text;
    if (blockers.length) status.append(...blockers.map(blockRow));
    // A dedicated row also covers discovery failures with no eligible offer.
    const hidden = !issue || dialog.open;
    if (problem.hidden !== hidden) problem.hidden = hidden;
    const notice = hidden ? "" : t("桌面更新 · ", "Desktop update · ") +
      [issue, ...blockers.map(block => [blockText(block), block.target && destinations[block.target.kind]].filter(Boolean).join(" · "))].join("\n");
    if (problem.textContent !== notice) problem.textContent = notice;
    reminder(verified && !disabled ? offer?.latest : undefined, dialog.open);
  }

  function show() {
    if (!dialog.open) dialog.showModal();
    render();
  }
  open.onclick = event => {
    if (!open.hidden && event.detail <= 1 && !dialog.open) show();
  };
  details.onclick = event => {
    if (event.detail > 1 || details.hidden) return;
    const origin = owner;
    workbench.toWorkbench(() => {
      if (owner === origin && owner === session.connection && !details.hidden && !otherLayerOpen()) show();
    });
  };
  close.onclick = () => { if (!isFrozen()) dialog.close(); };
  dialog.onclose = () => {
    render();
    if (open.hidden && document.activeElement === document.body) byId("open-settings").focus();
  };
  dialog.oncancel = event => {
    if (!isFrozen()) return;
    event.preventDefault();
    stop();
  };
  // The command palette lives above dialogs and can dispatch global commands.
  window.addEventListener("keydown", event => {
    if (!dialog.open) return;
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === "k") {
      event.preventDefault();
      event.stopImmediatePropagation();
    }
    if (event.key === "Enter" && (event.repeat || event.isComposing || event.keyCode === 229)) event.preventDefault();
  }, true);

  function otherLayerOpen() {
    return Array.from(document.body.querySelectorAll("dialog:modal, :popover-open")).some(node => node !== dialog);
  }
  document.addEventListener("beforetoggle", event => {
    const node = event.target;
    if (isFrozen() && node !== dialog && node instanceof HTMLElement && (node.tagName === "DIALOG" || node.popover)
        && (event as ToggleEvent).newState === "open") stop(layerOpen);
  }, true);

  mode.onchange = event => {
    const next = mode.value;
    if (!event.isTrusted || mode.disabled || !state?.lease || owner !== session.connection
      || next === state.mode || next !== "auto_download" && next !== "check_only" && next !== "manual") return render();
    const { lease } = state;
    setting = next;
    render();
    void desktop_update({ action: "set_mode", lease, mode: next }).catch(error => {
      if (owner !== session.connection || state?.lease !== lease || setting !== next) return;
      setting = undefined;
      issue = rejection(error);
      render();
    });
  };
  check.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || check.disabled || !state?.lease || owner !== session.connection) return;
    const { lease } = state;
    requested = true;
    issue = "";
    blockers = [];
    render();
    void desktop_update({ action: "check", lease }).catch(error => {
      if (owner !== session.connection || state?.lease !== lease || !requested) return;
      requested = false;
      issue = rejection(error);
      render();
    });
  };
  download.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || !dialog.open || download.disabled || offer?.kind !== "found"
      || owner !== session.connection) return;
    const { ticket } = offer;
    const active = transfer = { ticket, downloading: true };
    issue = "";
    blockers = [];
    render();
    status.focus();
    void desktop_update({ action: "download", ticket }).catch(error => {
      if (owner !== session.connection || transfer !== active || transfer.bytes) return;
      transfer = undefined;
      issue = rejection(error);
      render();
    });
  };

  function inspect() {
    const local = drafts();
    const edits = checkpoint();
    const operations = operationCheckpoint();
    const blocks = [...local.blockers, ...edits.blockers, ...operations.blockers];
    const writes = writesInProgress();
    if (writes.length) blocks.push({ location: writes.join(", "), target: { kind: "receipts" },
      reason: t("请等待写入回执，勿重复提交。", "Wait for the write receipt. Do not resubmit.") });
    if (otherLayerOpen()) blocks.push({ location: t("当前窗口", "Current window"), reason: layerOpen });
    blockers = blocks;
    blockedOwner = owner;
    return { generation: session.generation, edits: edits.generation, drafts: local.generation, operations: operations.generation };
  }

  function retire() {
    if (transfer) consumed.add(transfer.ticket);
    if (offer) consumed.add(offer.ticket);
    transfer = offer = undefined;
    requested = currentVersion = false;
  }

  function finish(reason: string) {
    // A failed handoff can report its reason before the paused bridge emits
    // Disconnected. Keep the reason and reconnect only on that transition.
    if (isFrozen()) {
      recovering = true;
      document.body.inert = false;
      resume();
    }
    discoveryFailed = !attempt && !transfer?.downloading && !transfer?.cancelling;
    if (attempt?.stage !== "cancel" || !issue) {
      issue = reason;
      blockers = [];
    }
    attempt = undefined;
    retire();
    progress = "";
    render();
  }

  function submit(active: Attempt) {
    const { stage: action, ticket } = active;
    void desktop_update({ action, ticket }).catch(error => {
      // Channel events may arrive before the command promise settles.
      if (attempt !== active || active.stage !== action || owner !== session.connection) return;
      finish(rejection(error));
    });
  }
  function stop(reason = "") {
    if (!attempt || attempt.stage === "cancel") return;
    attempt.stage = "cancel";
    issue = reason;
    progress = cancelling;
    render();
    if (dialog.open) status.focus();
    submit(attempt);
  }
  function cancelCatalogCheck() {
    if (transfer && !transfer.downloading && catalog?.ticket === transfer.ticket) catalog.controller.abort();
  }
  cancel.onclick = cancelAbout.onclick = event => {
    if (event.detail > 1 || owner !== session.connection) return;
    if (!transfer) return stop();
    if (transfer.cancelling) return;
    const active = transfer;
    active.cancelling = true;
    cancelCatalogCheck();
    render();
    if (dialog.open) status.focus();
    void desktop_update({ action: "cancel", ticket: active.ticket }).catch(error => {
      if (transfer !== active || owner !== session.connection) return;
      active.cancelling = false;
      issue = rejection(error);
      render();
    });
  };

  install.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || !dialog.open || install.disabled || offer?.kind !== "available"
      || attempt || owner !== session.connection || consumed.has(offer.ticket)) return;
    const mark = inspect();
    issue = blockers.length ? paused : "";
    if (!blockers.length) {
      consumed.add(offer.ticket);
      attempt = { ...mark, ticket: offer.ticket, stage: "prepare" };
      progress = phases.verifying;
      submit(attempt);
    }
    render();
    status.focus();
  };

  function ready(ticket: string) {
    if (attempt?.stage === "cancel") consumed.add(ticket);
    if (attempt?.stage !== "prepare") return;
    if (!ticket || consumed.has(ticket)) return stop(failures.changed);
    consumed.add(ticket);
    attempt.ticket = ticket;
    // No yield between the last readback, freezing the editor and command
    // paths, and handing the new ticket back to the same native connection.
    const result = inspect();
    if (blockers.length) return stop(paused);
    if (result.operations !== attempt.operations) return stop(t("准备安装期间出现了新回执，请核对后重新确认安装。",
      "A new receipt arrived during setup. Review it and confirm installation again."));
    if (result.generation !== attempt.generation || result.edits !== attempt.edits
      || result.drafts !== attempt.drafts || !freeze(result.edits)) return stop(changed);
    attempt.stage = "commit";
    progress = phases.waiting;
    show();
    document.body.inert = true; // Only the modal update dialog remains interactive.
    status.focus();
    if (attempt.stage !== "commit") return;
    if (!dialog.open || otherLayerOpen()) return stop(layerOpen);
    submit(attempt);
  }

  function refreshCatalog(ticket: string) {
    const connection = owner;
    if (catalog || connection?.status !== "connected" || limited() || !/^[0-9a-f]{32}$/.test(ticket)) return;
    const ack = connection.negotiated;
    const controller = new AbortController();
    catalog = { ticket, controller };
    const current = () => connection === owner && connection === session.connection
      && connection.negotiated === ack && controller === catalog?.controller;
    void syncUpdateCatalog({ ack, current, signal: controller.signal }, catalogStatus)
      .finally(() => { if (catalog?.controller === controller) catalog = undefined; });
  }

  function receive(event: UpdateEvent) {
    if (event.kind === "state") {
      if (state?.lease && event.lease && state.lease !== event.lease) return;
      state = event;
      if (setting === state.mode || state.unavailable) setting = undefined;
      if (retryTimer !== undefined) window.clearTimeout(retryTimer);
      if (state.retry_at && limited()) retryTimer = window.setTimeout(render, Date.parse(state.retry_at) - Date.now() + 1);
      if (state.unavailable) {
        if (attempt) return finish(unavailable[state.unavailable]);
        retire();
      }
      return render();
    }
    if (!state?.lease) return;
    switch (event.kind) {
      case "checking":
        if (isFrozen() || !event.ticket || consumed.has(event.ticket)
          || event.ticket === transfer?.ticket || event.ticket === offer?.ticket) return;
        // The native scheduler can withdraw an offer before the WebView sees
        // this frame. A racing click's stale-ticket rejection belongs to it.
        attempt = undefined;
        progress = "";
        retire();
        issue = "";
        blockers = [];
        transfer = { ticket: event.ticket, downloading: false };
        refreshCatalog(event.ticket);
        break;
      case "downloading":
        if (!transfer || event.ticket !== transfer.ticket || transfer.cancelling) return;
        transfer.downloading = true;
        transfer.bytes = event;
        break;
      case "hidden":
        if (attempt) return;
        const checked = !!transfer;
        retire();
        currentVersion = checked;
        issue = "";
        blockers = [];
        break;
      case "found":
      case "available":
        if (attempt || limited() || !event.ticket || consumed.has(event.ticket)
          || event.ticket === transfer?.ticket || event.ticket === offer?.ticket) return;
        retire();
        if (discoveryFailed) issue = "";
        discoveryFailed = false;
        recovering = false;
        offer = event;
        byId("update-versions").textContent = t(`当前版本 ${event.current} → 新版本 ${event.latest}`,
          `Current ${event.current} → New ${event.latest}`);
        // Rust selects and bounds the localized excerpt. It is never markup.
        byId("update-summary").textContent = Array.from(event.summary.split("\n", 3).join("\n")).slice(0, 480).join("");
        byId("update-highlights").hidden = !event.summary;
        byId("update-verification").textContent = event.kind === "found"
          ? t("发布签名已验证。下载后将核对安装包。", "Release signature verified. The installer will be checked after download.")
          : t("已按发布签名、SHA-256 摘要及校验清单核对安装包。安装前将再次核验。",
            "Installer verified against the release signature, SHA-256 digest and checksums. It will be checked again before installation.");
        break;
      case "progress":
        if (!attempt || attempt.stage === "cancel" || (event.phase === "waiting") !== (attempt.stage === "commit")) return;
        progress = phases[event.phase];
        break;
      case "ready": return ready(event.ticket);
      case "failed":
        if (event.code === "cancelled") cancelCatalogCheck();
        return finish(failures[event.code]);
    }
    render();
  }

  function sync() {
    const connection = session.connection;
    if (owner === connection) return;
    catalog?.controller.abort();
    catalog = undefined;
    catalogStatus.textContent = "";
    if (channel) channel.onmessage = () => {};
    channel = undefined;
    owner = connection;
    state = setting = undefined;
    if (retryTimer !== undefined) window.clearTimeout(retryTimer);
    if (attempt || transfer || requested) finish(disconnected);
    retire();
    consumed.clear();
    if (dialog.open && !issue) dialog.close();
    render();
    const reconnect = recovering;
    recovering = false;
    if (connection.status === "disconnected" && !connection.error && reconnect) {
      queueMicrotask(() => { if (session.connection === connection) void session.connect(); });
    }
    if (connection.status !== "connected" || connection.negotiated.mode !== "persistent") return;
    const current = () => connection === owner && connection === session.connection;
    channel = new Channel<UpdateEvent>(event => { if (current()) receive(event); });
    void desktop_update({ action: "watch", events: channel }).catch(() => {
      if (current() && !state && !issue) finish(t("无法检查桌面更新。请重新连接后再试。", "Can’t check for desktop updates. Reconnect to try again."));
    });
  }
  return sync;
}
