import { isFrozen, type Edit, type EditContext } from "./edit-queue";
import { t } from "./i18n";

export type SettingsSaves = ReturnType<typeof createSettingsSaves>;
export type SettingsBadge = [state: "idle" | "reading" | "error" | "draft" | "saved", text: string];

// Display and navigation for the Settings panel. Serialization, draft ownership
// and receipt locks belong to the window-wide editor queue.
export function createSettingsSaves(idle?: () => SettingsBadge | undefined) {
  const badge = document.getElementById("settings-save-status")!;
  let manual = false;
  let scheduled: Pick<Edit<unknown>, "pause" | "flush" | "pending"> | undefined;
  let running = false;
  let continuation: (() => void) | undefined;
  let failed = false;
  let generation = 0;

  function paint(state: string, text: string, title = text) {
    badge.dataset.state = state;
    badge.classList.toggle("sc-busy", state === "reading" || state === "saving");
    badge.classList.toggle("sc-done", state === "saved");
    badge.title = title;
    badge.textContent = text;
  }
  function status(error = "", failure?: SettingsBadge) {
    failed = !!error;
    if (error) {
      const display: SettingsBadge = failure ?? ["error", t("未生效", "Not applied")];
      paint(...display, error);
    } else if (manual || running || scheduled) paint("saving", t("写入中…", "Writing…"));
    else {
      const display: SettingsBadge = idle?.() ?? ["saved", t("已生效", "Applied")];
      paint(...display);
    }
  }
  function draft(text = t("草稿", "Draft")) { paint("draft", text); }
  function cancel() {
    scheduled?.pause(t("已保留草稿，请继续编辑。", "Draft retained. Edit to resume."));
    scheduled = continuation = undefined;
  }
  function pending() { return manual || running || !!scheduled?.pending(); }
  function schedule<T>(edit: Edit<T>, raw: T, safe: Partial<T> | undefined, missing: boolean,
    immediate: boolean, run?: (ctx: EditContext) => Promise<void>, reason?: string) {
    const token = ++generation;
    failed = false;
    continuation = undefined;
    scheduled = run ? edit : undefined;
    edit.change(raw, safe, { missing, immediate, ...(reason && { reason }),
      ...(run && { cancelled() {
        if (token !== generation) return;
        scheduled = continuation = undefined;
        draft(t("草稿已保留，请核实后继续编辑。", "Draft retained. Review it before continuing."));
      }, async run(ctx) {
        if (scheduled === edit) scheduled = undefined;
        running = true;
        status();
        try { await run(ctx); }
        finally {
          running = false;
          if (!failed) {
            const retained = edit.read();
            if (retained && !scheduled) draft(retained.reason);
            else status();
          }
          const next = continuation;
          if (next && !pending()) {
            continuation = undefined;
            queueMicrotask(next);
          }
        }
      } }),
    });
    if (edit.problem()) status(edit.problem());
    if (!run || scheduled === edit && !edit.pending()) {
      scheduled = undefined;
      draft(edit.read()?.reason);
    } else if (scheduled) status();
  }
  return {
    schedule, cancel, status, draft, pending,
    flush() { scheduled?.flush(); },
    more: () => !!scheduled?.pending(),
    manual(value: boolean) { manual = value; if (manual) status(); },
    blocked: isFrozen,
    fail: status,
    beforeLeave(next: () => void) {
      scheduled?.flush();
      if (!running && !scheduled?.pending()) return false;
      continuation = next;
      return true;
    },
  };
}
