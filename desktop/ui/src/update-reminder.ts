import { t } from "./i18n";

// Only a verified offer needs a timer. Recheck the foreground and the live
// workbench after a quiet interval, without running an exit checkpoint.
export function createUpdateReminder(idle: () => boolean, review: () => void) {
  const banner = document.getElementById("update-reminder")!;
  const shown = new Set<string>();
  let version: string | undefined;
  let timer: number | undefined;

  function schedule() {
    if (timer !== undefined) window.clearTimeout(timer);
    timer = undefined;
    if (!version || shown.has(version) || document.visibilityState !== "visible") return;
    timer = window.setTimeout(() => {
      timer = undefined;
      if (!version || document.visibilityState !== "visible" || !document.hasFocus()) return;
      if (document.activeElement?.matches("input, textarea, select, [contenteditable]") || !idle()) return schedule();
      shown.add(version);
      document.getElementById("update-reminder-text")!.textContent = t(
        "StarsCode " + version + " 已校验，可安装。", "StarsCode " + version + " is verified and ready to install.");
      banner.hidden = false;
    }, 5000);
  }

  document.getElementById("later-update")!.onclick = () => { banner.hidden = true; };
  document.getElementById("review-update")!.onclick = () => { if (!banner.hidden) review(); };
  for (const name of ["keydown", "input", "pointerdown", "wheel", "focus"]) window.addEventListener(name, schedule, true);
  document.addEventListener("visibilitychange", schedule);
  return (latest: string | undefined, reviewing: boolean) => {
    if (latest && reviewing) shown.add(latest);
    if (version === latest && !reviewing) return;
    banner.hidden = true;
    version = latest;
    schedule();
  };
}
