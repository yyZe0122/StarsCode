export const languageKey = "starscode.language";

declare global {
  interface Window {
    __STARSCODE_SYSTEM_LANGUAGE__?: "zh" | "en";
  }
}

export function languagePreference(): "system" | "zh" | "en" {
  try {
    const saved = localStorage.getItem(languageKey);
    if (saved === "zh" || saved === "en") return saved;
  } catch {
    // Storage can be disabled. Keep the system default for this window.
  }
  return "system";
}

function systemLanguage() {
  const native = globalThis.window?.__STARSCODE_SYSTEM_LANGUAGE__;
  if (native === "zh" || native === "en") return native;
  const first = globalThis.navigator?.languages?.[0] || globalThis.navigator?.language;
  return first?.split("-")[0].toLowerCase() === "zh" ? "zh" : "en";
}

// Keep module-level labels, formatters and later updates in the same language.
const preference = languagePreference();
export const language = preference === "system" ? systemLanguage() : preference;
export const locale: "zh-CN" | "en-US" = language === "zh" ? "zh-CN" : "en-US";

export function t(zh: string, en: string): string {
  return language === "zh" ? zh : en;
}

// Run once, before any dynamic text or user content is attached.
export function localizePage() {
  document.documentElement.lang = locale;
  if (language === "en") {
    document.querySelectorAll<HTMLElement>("[data-en]").forEach(node => {
      node.textContent = node.dataset.en!;
    });
    for (const attr of ["title", "placeholder", "aria-label", "aria-description"]) {
      const marker = `data-en-${attr}`;
      document.querySelectorAll(`[${marker}]`).forEach(node => node.setAttribute(attr, node.getAttribute(marker)!));
    }
  }
  document.body.hidden = false;
}
