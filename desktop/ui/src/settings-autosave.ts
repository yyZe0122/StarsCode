import { t } from "./i18n";

export type SettingsSaves = ReturnType<typeof createSettingsSaves>;
type Domain = "config" | "prompt";
type Job = () => Promise<void>;

// The active settings page owns the debounce. Navigation flushes it and
// waits for the entire FIFO (including edits made during a write) to settle.
export function createSettingsSaves() {
  const badge = document.getElementById("settings-save-status")!;
  const queue: Job[] = [];
  let running = false;
  let manual = false;
  let timer: number | undefined;
  let deferred: (() => void) | undefined;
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
    if (frozen === domain) frozen = undefined;
    draft = false;
    error = "";
    paint();
  }

  function flush() {
    window.clearTimeout(timer);
    const save = deferred;
    deferred = undefined;
    save?.();
    paint();
  }
  function schedule(save: () => void, immediate: boolean) {
    if (frozen) return;
    window.clearTimeout(timer);
    deferred = save;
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
      while (queue.length) await queue.shift()!();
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
    discardText() { window.clearTimeout(timer); deferred = undefined; paint(); },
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
    enqueue(job: Job) {
      if (frozen) return;
      queue.push(job);
      draft = false;
      error = "";
      if (!running && !manual) void drain();
    },
    beforeLeave(next: () => void) {
      flush();
      if (!running && !queue.length) return false;
      continuation = next;
      return true;
    },
  };
}
