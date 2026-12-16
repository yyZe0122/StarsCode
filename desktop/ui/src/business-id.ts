import { t } from "./i18n";

export const businessIdHint = t(
  "请输入 1–64 个 Unicode 码点，不能全为空白或含控制字符。首尾空格会保留。",
  "Use 1–64 Unicode code points, including a non-whitespace character and no control characters. Leading and trailing spaces are preserved.",
);

// Unicode mode counts a surrogate pair once and rejects unpaired surrogates
// as Cs. Never trim or normalize an ID before validating or comparing it.
export function validBusinessId(value: string): boolean {
  return typeof value === "string" && /^[^\p{Cc}\p{Cs}]{1,64}$/u.test(value) && /\P{White_Space}/u.test(value);
}

// Single-line inputs strip CR/LF before the input event. Reject a multiline
// paste or drop instead of silently addressing a different role or template.
export function setupBusinessIdInput(field: HTMLInputElement) {
  field.title = businessIdHint;
  function rejectLines(event: ClipboardEvent | DragEvent, data: DataTransfer | null) {
    if (!data || !/[\r\n]/.test(data.getData("text/plain"))) return;
    event.preventDefault();
    const previous = field.validity.customError ? field.validationMessage : "";
    field.setCustomValidity(businessIdHint);
    field.reportValidity();
    field.setCustomValidity(previous);
  }
  field.addEventListener("paste", event => rejectLines(event, event.clipboardData));
  field.addEventListener("drop", event => rejectLines(event, event.dataTransfer));
}

const utf8 = new TextEncoder();

// Match Core's order for identifiers and the keys of workflow progress pages.
export function compareBusinessIds(a: string, b: string): number {
  const left = utf8.encode(a);
  const right = utf8.encode(b);
  const length = Math.min(left.length, right.length);
  for (let i = 0; i < length; i++) {
    if (left[i] !== right[i]) return left[i] - right[i];
  }
  return left.length - right.length;
}
