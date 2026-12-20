import { Channel } from "@tauri-apps/api/core";
import { desktop_update, writesInProgress, type UpdateEvent } from "./bridge";
import { checkpoint, freeze, isFrozen, resume } from "./edit-queue";
import { t } from "./i18n";
import { operationCheckpoint } from "./operation-receipts";
import { iconButton } from "./star-icons";
import type { ThreadSession } from "./session";
import type { ConnectionState } from "./types";
import "./desktop-update.css";

type Offer = Extract<UpdateEvent, { kind: "available" }>;
type Blocker = { location: string; reason: string };
type Checkpoint = { generation: number; blockers: Blocker[] };
type Attempt = {
  edits: number;
  drafts: number;
  operations: number;
  ticket: string;
  stage: "prepare" | "commit" | "cancel";
};

const phases = {
  verifying: t("正在核对发布签名、版本与清单…", "Checking the release signature, version and checksums…"),
  downloading: t("正在下载并校验安装包…", "Downloading and verifying the installer…"),
  starting: t("正在准备安装…", "Preparing to install…"),
  waiting: t("正在等待本机 Core 安全退出。请关闭使用该 Core 的其他窗口和终端。通常需空闲 60 秒，最多等待 90 秒。",
    "Waiting for the local Core to exit safely. Close other windows and terminals using this Core. It normally exits after 60 idle seconds. The update waits up to 90 seconds."),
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
  timeout: t("等待超时。请关闭其他客户端，确认任务已结束后重试。", "Timed out. Close other clients and check that tasks have finished before retrying."),
  cancelled: t("已取消更新。", "Update cancelled."),
};
const disconnected = t("连接已变化，更新已停止。请重新连接后再试。", "Connection changed. Update stopped. Reconnect and try again.");
const changed = t("下载期间编辑已变化。请核对最新草稿后重新点击更新。",
  "Edits changed during download. Review the latest drafts before starting the update again.");
const layerOpen = t("请先处理其他对话框或关闭弹出面板。", "Finish the other dialog or close the open popover first.");

export function createDesktopUpdate(session: ThreadSession, drafts: () => Checkpoint) {
  const byId = (id: string) => document.getElementById(id)!;
  const open = iconButton(byId("open-update") as HTMLButtonElement, "download", t("有新版可用，查看更新", "Update available. View details"));
  const dialog = byId("desktop-update") as HTMLDialogElement;
  const close = iconButton(byId("close-update") as HTMLButtonElement, "close", t("关闭", "Close"));
  const install = byId("install-update") as HTMLButtonElement;
  const cancel = byId("cancel-update") as HTMLButtonElement;
  const status = byId("update-status");
  const problem = byId("update-problem");
  let owner: ConnectionState | undefined;
  let channel: Channel<UpdateEvent> | undefined;
  let offer: Offer | undefined;
  let attempt: Attempt | undefined;
  let consumed = "";
  let issue = "";
  let progress = "";
  let recovering = false;
  let discoveryFailed = false;

  function render() {
    open.hidden = !offer;
    byId("update-details").hidden = !offer;
    close.hidden = isFrozen();
    install.hidden = !offer || !!attempt;
    cancel.hidden = !attempt;
    cancel.disabled = attempt?.stage === "cancel";
    status.hidden = !issue && !progress;
    status.classList.toggle("warning", !!issue);
    status.textContent = [issue, progress].filter(Boolean).join("\n");
    // A dedicated row also covers discovery failures with no eligible offer.
    problem.hidden = !issue || dialog.open;
    problem.textContent = problem.hidden ? "" : t("桌面更新 · ", "Desktop update · ") + issue;
  }

  function show() {
    if (!dialog.open) dialog.showModal();
    render();
  }
  open.onclick = event => {
    if (offer && event.detail <= 1 && !dialog.open) show();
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

  function inspect() {
    const local = drafts();
    const edits = checkpoint();
    const operations = operationCheckpoint();
    const blocks = [...local.blockers, ...edits.blockers, ...operations.blockers];
    const writes = writesInProgress();
    if (writes.length) blocks.push({ location: writes.join(", "),
      reason: t("请等待写入回执，勿重复提交。", "Wait for the write receipt. Do not resubmit.") });
    if (otherLayerOpen()) blocks.push({ location: t("当前窗口", "Current window"), reason: layerOpen });
    const reason = blocks.length ? [
      t("更新已暂停。请处理以下事项后再试。", "Update paused. Resolve the following items before trying again."),
      ...blocks.map(({ location, reason }) => location + " · " + reason),
      operations.blockers.length && t("请在「通知与回执」中逐项核实原请求。", "Verify each original request in Notifications and receipts."),
      edits.blockers.length && t("请回到对应编辑页，核实保存结果或处理草稿。", "Return to the listed editor to verify the save or review the draft."),
    ].filter(Boolean).join("\n") : "";
    return { edits: edits.generation, drafts: local.generation, operations: operations.generation, reason };
  }

  function finish(reason: string) {
    // A failed handoff can report its reason before the paused bridge emits
    // Disconnected. Keep the reason and reconnect only on that transition.
    if (isFrozen()) {
      recovering = true;
      document.body.inert = false;
      resume();
    }
    discoveryFailed = !attempt;
    if (attempt?.stage !== "cancel" || !issue) issue = reason;
    attempt = undefined;
    offer = undefined;
    progress = "";
    render();
  }

  function submit(active: Attempt) {
    const { stage: action, ticket } = active;
    void desktop_update({ action, ticket }).catch(() => {
      // Channel events may arrive before the command promise settles.
      if (attempt !== active || active.stage !== action || owner !== session.connection) return;
      finish(failures.changed);
    });
  }
  function stop(reason = "") {
    if (!attempt || attempt.stage === "cancel") return;
    attempt.stage = "cancel";
    issue = reason;
    progress = t("正在取消更新…", "Cancelling update…");
    render();
    if (dialog.open) status.focus();
    submit(attempt);
  }
  cancel.onclick = event => { if (event.detail <= 1) stop(); };

  install.onclick = event => {
    if (!event.isTrusted || event.detail > 1 || !dialog.open || !offer || attempt || owner !== session.connection) return;
    const { edits, drafts, operations, reason } = inspect();
    issue = reason;
    if (!reason) {
      consumed = offer.ticket;
      attempt = { edits, drafts, operations, ticket: offer.ticket, stage: "prepare" };
      progress = phases.verifying;
      submit(attempt);
    }
    render();
    status.focus();
  };

  function ready(ticket: string) {
    if (attempt?.stage !== "prepare") return;
    if (!ticket || ticket === consumed) return stop(failures.changed);
    attempt.ticket = ticket;
    // No yield between the last readback, freezing the editor and command
    // paths, and handing the new ticket back to the same native connection.
    const result = inspect();
    if (result.reason) return stop(result.reason);
    if (result.operations !== attempt.operations) return stop(t("下载期间出现了新回执，请核对后重新点击更新。",
      "A new receipt arrived during download. Review it before starting the update again."));
    if (result.edits !== attempt.edits || result.drafts !== attempt.drafts || !freeze(result.edits)) return stop(changed);
    attempt.stage = "commit";
    progress = phases.waiting;
    show();
    document.body.inert = true; // Only the modal update dialog remains interactive.
    status.focus();
    if (attempt.stage !== "commit") return;
    if (!dialog.open || otherLayerOpen()) return stop(layerOpen);
    submit(attempt);
  }

  function receive(event: UpdateEvent) {
    switch (event.kind) {
      case "hidden":
        if (attempt) return;
        offer = undefined;
        if (dialog.open) dialog.close();
        issue = "";
        break;
      case "available":
        if (attempt || !event.ticket || event.ticket === consumed) return;
        if (discoveryFailed) issue = "";
        discoveryFailed = false;
        recovering = false;
        offer = event;
        byId("update-versions").textContent = t(`当前版本 ${event.current} → 新版本 ${event.latest}`,
          `Current ${event.current} → New ${event.latest}`);
        // Rust selects and bounds the localized excerpt. It is never markup.
        byId("update-summary").textContent = event.summary;
        byId("update-highlights").hidden = !event.summary;
        break;
      case "progress":
        if (!attempt || attempt.stage === "cancel") return;
        progress = phases[event.phase];
        break;
      case "ready": return ready(event.ticket);
      case "failed": return finish(failures[event.code]);
    }
    render();
  }

  function sync() {
    const connection = session.connection;
    if (owner === connection) return;
    if (channel) channel.onmessage = () => {};
    channel = undefined;
    owner = connection;
    if (attempt) finish(disconnected);
    offer = undefined;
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
      if (current() && !offer && !issue) finish(t("无法检查桌面更新。请重新连接后再试。", "Can’t check for desktop updates. Reconnect to try again."));
    });
  }
  return sync;
}
