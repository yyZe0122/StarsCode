/// <reference types="vite/client" />
import apache from "../../../LICENSE?raw";
import runtime from "./runtime-notices.txt?raw";
import tabler from "./tabler-icons-LICENSE.txt?raw";
import { desktop_update, open_project_page } from "./bridge";
import { bindContextMenu, copyItem } from "./context-menu";
import { t } from "./i18n";
import { starIcon } from "./star-icons";
import "./about.css";

export function createAbout(page: HTMLElement) {
  const version = page.querySelector<HTMLElement>("#about-version")!;
  let versionRequested = false;
  const licenses = page.querySelector<HTMLButtonElement>("#about-license")!;
  const notices = page.querySelector<HTMLElement>("#about-notices")!;
  let visit = 0;

  function link(name: "star" | "issues", open: () => Promise<void>) {
    const button = page.querySelector<HTMLButtonElement>("#about-" + name)!;
    const error = page.querySelector<HTMLElement>("#about-" + name + "-error")!;
    button.prepend(starIcon(name));
    button.onclick = async event => {
      if (!event.isTrusted || event.detail > 1 || page.hidden || button.hasAttribute("aria-disabled")) return;
      const current = visit;
      error.hidden = true;
      // Keep keyboard focus and block duplicate opens while the native command is pending.
      button.setAttribute("aria-disabled", "true");
      try {
        await open();
      } catch {
        if (current === visit && !page.hidden) error.hidden = false;
      } finally {
        button.removeAttribute("aria-disabled");
      }
    };
  }

  link("star", () => open_project_page());
  link("issues", () => open_project_page("issues"));
  page.querySelectorAll<HTMLElement>("code[tabindex]").forEach(url => {
    url.onfocus = () => window.getSelection()?.selectAllChildren(url);
    bindContextMenu(url, () => ({ items: [copyItem(t("复制地址", "Copy address"), url.textContent!)] }));
  });

  notices.querySelector("#about-apache")!.textContent = apache;
  notices.querySelector("#about-runtime")!.textContent = runtime;
  notices.querySelector("#about-tabler")!.textContent = tabler;
  licenses.prepend(starIcon("license"));
  function expand(show: boolean) {
    licenses.setAttribute("aria-expanded", String(show));
    notices.hidden = !show;
    if (show) licenses.parentElement!.scrollIntoView({ block: "start" });
  }
  licenses.onclick = () => expand(notices.hidden);

  window.addEventListener("pagehide", () => { visit++; });
  return function openAbout() {
    visit++;
    page.querySelectorAll<HTMLElement>('[role="alert"]').forEach(error => { error.hidden = true; });
    expand(false);
    notices.querySelectorAll("details").forEach(details => { details.open = false; });
    version.focus({ preventScroll: true });
    if (versionRequested) return;
    versionRequested = true;
    void desktop_update({ action: "version" }).then(value => {
      version.textContent = value ? t("桌面版本 ", "Desktop version ") + value : t("桌面版本未标注", "Desktop version not specified");
    }).catch(() => {
      versionRequested = false;
      version.textContent = t("无法读取桌面版本。请重新打开关于页。", "Can’t read the desktop version. Reopen About to retry.");
    });
  };
}
