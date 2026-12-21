import { t } from "./i18n";
import { supportsContinuity } from "./shared-wire";
import type { CatalogCapability, HandoffContinuity, Negotiated } from "./types";

const labels: Record<keyof HandoffContinuity, string> = {
  resume: t("恢复原会话", "Resume the original session"),
  progress_proof: t("核实原线程进度", "Verify original thread progress"),
  structured_history: t("接收结构化历史", "Receive structured history"),
  text_context: t("接收文字上下文", "Receive text context"),
  context_recall: t("查回历史", "Recall history"),
  delivery_receipt: t("确认投递", "Confirm delivery"),
};
const unnegotiated = t("本次连接未协商交接能力。", "Handoff capabilities were not negotiated on this connection.");

function status(c: CatalogCapability) {
  if (c.state === "allowed") return t("支持", "Supported");
  if (c.reason === "acp_resume_required") return t("须由程序声明支持恢复", "The program must advertise session recovery");
  if (c.reason === "progress_verification_required") return t("发送前须核验末轮", "Check the last turn before sending");
  if (c.reason === "recall_registration_required") return c.state === "blocked"
    ? t("本轮未注册查回工具", "Recall tool unavailable this turn") : t("须先注册查回工具", "Requires the recall tool");
  return t("不可用", "Unavailable");
}

export function continuityDetails(v?: HandoffContinuity) {
  return v ? (Object.keys(labels) as (keyof HandoffContinuity)[]).map(k => labels[k] + " · " + status(v[k])).join("\n") : unnegotiated;
}

export function handoffHint(ack: Negotiated, v?: HandoffContinuity) {
  const selection = t("选中不会发送。", "Selecting a model sends nothing. ");
  if (!supportsContinuity(ack)) return selection + unnegotiated + t("切回时若无法核实原线程，可确认后带上本对话的文字，在新线程继续。",
    " If the original thread can’t be verified on return, you can confirm a new thread with text from this chat.");
  if (!v) return selection + t("目标能力待核实，请以本轮准备结果为准。", "Check the target’s capabilities in the handoff preview.");
  if (v.text_context.state === "conditional" || v.delivery_receipt.state === "conditional") return selection
    + t("程序须先声明支持恢复原会话，才能接收文字上下文并确认投递。", "To receive text and confirm delivery, the program must support session recovery.");
  if (v.resume.state === "blocked") return selection + t("可交接文字，无法恢复原会话。再次使用须确认新开线程。",
    "Text handoff is available. The original session cannot resume. Confirm a new thread to use it again.");
  const resume = v.resume.state === "conditional" ? t("恢复原会话取决于程序声明。", "Resuming depends on the program. ") : "";
  return selection + resume + (v.progress_proof.state === "blocked"
    ? t("切回时无法核实原线程进度，须确认新开线程并交接文字。", "Progress cannot be verified on return. Confirm a new thread with text context.")
    : t("切回时须先核实原线程进度，再补充选定的文字。", "On return, verify thread progress before adding selected text."));
}
