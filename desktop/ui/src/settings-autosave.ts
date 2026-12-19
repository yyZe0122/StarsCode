import { t } from "./i18n";

export type SettingsSaves = ReturnType<typeof createSettingsSaves>;
type Domain = "config" | "prompt";
type Job = () => Promise<void>;
type Save = { run: Job; target?: object };

// A running write owns its snapshot. Only the latest unsent edit for its
// target is needed, and it must read the baseline *after* the previous receipt.
export function createSettingsSaves() {
  const badge = document.getElementById("settings-save-status")!;
  const queue: Save[] = [];
  let running = false;
  let manual = false;
  let timer: number | undefined;
  let deferred: Save | undefined;
  let continuation: (() => void) | undefined;
  let frozen: Domain | undefined;
  let error = "";
  let draft = false;

  function paint() {
    const saving = manual || running || !!deferred;
    badge.dataset.state = frozen || error ? "error" : saving ? "saving" : draft ? "draft" : "saved";
    badge.title = error;
    badge.textContent = frozen === "config" ? t("请核实配置", "Verify settings")
      : frozen === "prompt" ? t("请核实提示词", "Verify prompt")
      : error ? t("未保存", "Not saved") : saving ? t("保存中…", "Saving…")
      : draft ? t("草稿", "Draft") : t("已保存", "Saved");
  }

  function cancel() {
    window.clearTimeout(timer);
    deferred = undefined;
    queue.length = 0;
    continuation = undefined;
    paint();
  }
  function fail(reason: string, lock?: Domain) {
    error = reason;
    if (lock) frozen = lock;
    cancel();
  }
  function verified(domain: Domain) {
    if (frozen && frozen !== domain) return;
    if (frozen === domain) frozen = undefined;
    draft = false;
    error = "";
    paint();
  }

  function enqueue(save: Save) {
    if (frozen) return;
    queue.push(save);
    draft = false;
    error = "";
    if (!running && !manual) void drain();
  }
  function flush() {
    window.clearTimeout(timer);
    const save = deferred;
    deferred = undefined;
    if (save) enqueue(save);
    paint();
  }
  function unschedule(target: object) {
    if (deferred?.target === target) {
      window.clearTimeout(timer);
      deferred = undefined;
    }
    const index = queue.findIndex(save => save.target === target);
    if (index >= 0) queue.splice(index, 1);
  }
  function schedule(target: object, run: Job, immediate: boolean) {
    if (frozen) return;
    if (deferred && deferred.target !== target) flush();
    unschedule(target);
    deferred = { target, run };
    draft = false;
    error = "";
    if (immediate) flush();
    else {
      timer = window.setTimeout(flush, 450);
      paint();
    }
  }

  async function drain() {
    running = true;
    paint();
    try {
      while (queue.length) {
        await queue.shift()!.run();
        if (continuation && deferred) flush();
      }
    } finally {
      running = false;
      paint();
      const next = continuation;
      continuation = undefined;
      if (next && !frozen && !error) next();
    }
  }

  return {
    schedule, flush, cancel, fail, verified,
    discardText(target: object) { unschedule(target); paint(); },
    blocked: () => frozen,
    pending: () => running || !!deferred || !!queue.length,
    more: () => !!deferred || !!queue.length,
    manual(active: boolean) {
      manual = active;
      if (!active && !running && queue.length) void drain();
      else paint();
    },
    draft() { draft = true; error = ""; paint(); },
    status(reason = "") { draft = false; error = reason; paint(); },
    enqueue(run: Job) { enqueue({ run }); },
    beforeLeave(next: () => void) {
      flush();
      if (!running && !queue.length) return false;
      continuation = next;
      return true;
    },
  };
}
