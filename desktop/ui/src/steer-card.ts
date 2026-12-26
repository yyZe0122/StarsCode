import { t } from "./i18n";
import { element } from "./turn";
import type { HistoryInput } from "./types";

export function steerLabel() {
  const label = element("strong", t("引导", "Guidance"), "steer-label");
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", "M3 11 21 3l-8 18-2-8z M11 13 21 3");
  svg.append(path);
  label.prepend(svg);
  return label;
}

export function recordedSteer(input?: HistoryInput) {
  if (input?.kind === "user" && input.state === "recorded" && input.text !== undefined
    && input.bytes > 0 && input.bytes <= 8192 && new TextEncoder().encode(input.text).length === input.bytes) return input.text;
}

export function steerText(input?: HistoryInput) {
  return recordedSteer(input) ?? (input?.state === "unrecorded" ? t("未记录正文", "Text not recorded") : t("正文受限", "Text restricted"));
}

// Large inputs reuse their disclosure across history pages. Keep the marker
// on the existing summary, outside the asynchronously populated body.
export function markGuidance(content: HTMLElement, seq: string, continued: boolean) {
  const host = content.querySelector("summary, strong:not(.steer-label)") ?? content;
  if (host.querySelector(".steer-label")) return content;
  const label = steerLabel();
  label.dataset.delivery = continued ? "continued" : "applied";
  label.tabIndex = 0;
  label.dataset.link = label.dataset.anchor = seq + "-guidance";
  label.title = continued ? t("来自上一轮的排队引导", "Queued during the previous turn") : t("已送达本轮", "Delivered this turn");
  label.setAttribute("role", "img");
  label.setAttribute("aria-label", label.textContent + " · " + label.title);
  host.prepend(label);
  return content;
}
