import { setupBusinessIdInput } from "./business-id";
import { input, label } from "./provider-editor";
import type { WorkflowDiagnosticField } from "./types";
import { terminalChoices, type WorkflowDraft } from "./workflow-draft";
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

let listId = 0;
export function attemptChoices(input: HTMLInputElement, floor: number, raw = false) {
  const choices = element("datalist");
  choices.id = "workflow-attempts-" + ++listId;
  input.setAttribute("list", choices.id);
  // A number input maps incomplete text (for example "1e-") to "".
  input.type = raw ? "text" : "number";
  input.inputMode = "numeric";
  input.min = String(floor);
  input.max = "1024";
  input.step = "1";
  for (const n of new Set([floor, 16, 64, 128, 256, 512, 1024])) {
    if (n >= floor) choices.append(new Option(String(n), String(n)));
  }
  return choices;
}

export function retries(value: number | undefined, inherit = false) {
  const field = element("select");
  if (inherit) field.add(new Option(t("沿用默认值", "Use default"), ""));
  for (let i = 0; i <= 8; i++) field.add(new Option(String(i), String(i)));
  if (value !== undefined && !(Number.isInteger(value) && value >= 0 && value <= 8)) {
    const invalid = new Option(String(value) + t("（超出范围）", " (out of range)"), String(value));
    invalid.disabled = true;
    field.add(invalid);
  }
  field.value = String(value ?? "");
  return field;
}

export function createWorkflowSettings(draft: WorkflowDraft) {
  const { graph, changed } = draft;
  const fields = element("section", "", "workflow-settings");
  const id = input(graph.workflow_id);
  setupBusinessIdInput(id);
  id.required = true;
  id.oninput = () => draft.setId(id.value);
  const identity = label(t("星链 ID", "Chain ID"), id);
  const hint = element("p", "", "workflow-muted");
  const project = element("p",
    t("项目星链可随 Git 分享，请勿填写凭据或宿主配置。覆盖同名活动图只能改显示名、布局或降低预算。",
      "Project chains can be shared via Git. Omit credentials and host settings. Overrides may only change the name or layout, or lower limits."), "workflow-edit-note");
  const limits = graph.limits;
  const defaults = retries(limits.default_node_retries);
  const reworks = retries(limits.max_reworks_per_edge);
  const total = input(draft.attempts);
  total.required = true;
  defaults.oninput = () => { limits.default_node_retries = Number(defaults.value); changed(); };
  reworks.oninput = () => { limits.max_reworks_per_edge = Number(reworks.value); changed(); };
  total.oninput = () => { draft.setAttempts(total.value); changed("text"); };
  const budgets = element("div", "", "workflow-edit-row");
  budgets.append(label(t("默认重试", "Default retries"), defaults), label(t("单边返工上限", "Reworks per edge"), reworks));
  const repair = element("div", "", "workflow-terminal-repair");
  fields.append(identity, hint, project, repair, element("h4", t("尝试与返工上限", "Attempt and rework limits")),
    budgets, label(t("总尝试上限", "Total attempts"), total), attemptChoices(total, 1, true),
    element("p", t("总尝试为 1–1024，至少覆盖恒星一次、各终点及其前置中的每颗行星各一次。",
      "Set 1–1,024 attempts. Allow one for the star and one for each planet that is a terminal or a prerequisite of a terminal."), "workflow-muted"));
  const controls: Partial<Record<WorkflowDiagnosticField, HTMLElement>> = {
    limits: defaults, default_node_retries: defaults, max_reworks_per_edge: reworks, max_total_attempts: total,
  };
  function update() {
    if (id.value !== graph.workflow_id) id.value = graph.workflow_id;
    id.readOnly = !draft.creating;
    hint.textContent = draft.creating ? t("默认采用显示名。创建后 ID 和范围固定。", "Defaults to the name. ID and scope are fixed after creation.")
      : t("已有星链 ID 只读。", "Existing chain IDs are read-only.");
    project.hidden = draft.scope !== "project";
    // Invalid or duplicated references may not have a unique card to edit.
    repair.replaceChildren();
    const choices = terminalChoices(graph);
    graph.terminal_ids.forEach((terminal, i) => {
      if (choices.has(terminal) && graph.terminal_ids.indexOf(terminal) === i) return;
      const remove = element("button", t("移除无效终点 #", "Remove invalid terminal #") + (i + 1) + " · " + terminal, "danger-outline");
      remove.onclick = () => {
        graph.terminal_ids.splice(i, 1);
        changed();
        focus("terminal_ids");
      };
      repair.append(remove);
    });
    repair.hidden = !repair.childElementCount;
  }
  function focus(field?: WorkflowDiagnosticField) {
    const target = field === "terminal_ids" ? repair.querySelector("button") : field && controls[field];
    (target || id).focus();
  }
  update();
  draft.onChange(update);
  return { fields, focus, update };
}
