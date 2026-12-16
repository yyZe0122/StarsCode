import { choiceButton } from "./choice";
import { t } from "./i18n";
import { element } from "./turn";
import "./workflow-fields.css";

// Include unbound references as well as declarations. Adding a row must
// never silently reconnect an unrelated edge in a damaged graph.
export function nextWorkflowId(base: string, reserved: string[]) {
  const ids = new Set(reserved);
  if (!ids.has(base)) return base;
  let n = 2;
  while (ids.has(base + "-" + n)) n++;
  return base + "-" + n;
}

export function attemptChoices(input: HTMLInputElement, floor: number) {
  const choices = element("div", "", "workflow-attempts");
  input.type = "number";
  input.min = String(floor);
  input.max = "1024";
  input.step = "1";
  for (const n of new Set([floor, 16, 64, 128, 256, 512, 1024])) {
    if (n < floor) continue;
    const pick = choiceButton(String(n));
    pick.setAttribute("aria-label", t("总尝试上限 ", "Total attempt limit ") + n);
    pick.onclick = () => {
      input.value = String(n);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    };
    choices.append(pick);
  }
  return choices;
}
