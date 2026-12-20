import { t, locale } from "./i18n";
import { choiceButton } from "./choice";
import { element } from "./turn";
import type {
  ExecutionNode, Negotiated, WorkflowAmendment, WorkflowDecision, WorkflowDecisionAction,
  WorkflowLimitChanges, WorkflowPending, WorkflowRedirect,
} from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";
import { attemptChoices } from "./workflow-fields";
import { validAmendmentModel, verifyWorkflowModels, workflowModelChoice, type WorkflowPick } from "./workflow-model-choice";

export const decisionLabels = { continue: t("继续运行", "Continue run"), redirect: t("重定向", "Redirect"), amend: t("应用调整并继续", "Apply changes and continue"), terminate: t("永久终止实例", "Permanently terminate instance") };
const encoder = new TextEncoder();

type Decision = Extract<WorkflowPending, { kind: "needs_decision" }>;

// A new supervisor and the next planet invocation each spend one attempt.
// Amendments carry absolute limits, including any prior increases.
export function budgetRecovery(view: WorkflowSnapshot, pending: Decision) {
  const { total_attempts: used, remaining_attempts: left } = view.state;
  const total = used + left;
  const args: WorkflowLimitChanges = {};
  let label: string;
  if (pending.reason === "node_retries_exhausted" && pending.node_id) {
    const id = pending.node_id;
    const node = view.nodes.get(id)!;
    const current = node.retries + node.remaining_retries;
    if (current >= 8) return { notice: t("当前节点已达 8 次重试上限。", "This node has reached the limit of 8 retries.") };
    args.max_retries = { [id]: current + 1 };
    label = t(`给 ${id} 增加 1 次重试并继续`, `Add 1 retry for ${id} and continue`);
  } else if (pending.reason === "reworks_exhausted" && pending.edge_id) {
    const id = pending.edge_id;
    const edge = view.edges.get(id)!;
    const current = edge.reworks + edge.remaining_reworks;
    if (current >= view.graph.limits.max_reworks_per_edge) {
      return { notice: t("当前实例已达创建时的返工上限，可用新版预设重新启动。",
        "This run has reached its original rework cap. Start a new run with the updated preset.") };
    }
    args.max_reworks = { [id]: current + 1 };
    label = t("增加 1 次返工并继续", "Add 1 rework and continue");
  } else if (pending.reason === "total_attempts_exhausted") {
    const increase = Math.min(16, 1024 - total);
    if (increase <= 0) return { notice: t("已达 1024 次总尝试上限。", "The total attempt limit of 1,024 has been reached.") };
    args.max_total_attempts = total + increase;
    label = t(`总尝试 +${increase} 并继续`, `Add ${increase} total attempts and continue`);
  } else return;
  if (!args.max_total_attempts && left < 2) {
    if (used + 2 > 1024) return { notice: t("总尝试上限为 1024，已不足以启动新一轮并调用行星。",
      "The 1,024-attempt cap leaves too few attempts for a new turn and a planet call.") };
    args.max_total_attempts = used + 2;
    label += t(`（总尝试上限同步提高至 ${used + 2}）`, ` (also raise the total limit to ${used + 2})`);
  }
  if (pending.actions.includes("amend")) return { label, args };
}

function redirects(view: WorkflowSnapshot) {
  const select = element("select");
  const choices = new Map<string, WorkflowRedirect>();
  select.add(new Option(t("请选择就绪节点或返工边", "Choose a ready node or rework edge"), ""));
  for (const { node_id, kind } of view.graph.nodes) {
    if (kind === "star" || !view.nodes.get(node_id)!.ready) continue;
    const key = "node/" + node_id;
    choices.set(key, { node_id });
    select.add(new Option((kind === "human_gate" ? t("人工门 ", "Human gate ") : t("行星 ", "Planet ")) + node_id, key));
  }
  for (const edge of view.graph.edges) {
    if (edge.kind !== "rework") continue;
    const { edge_id } = edge;
    const { review_seq, remaining_reworks } = view.edges.get(edge_id)!;
    if (!review_seq || !remaining_reworks) continue;
    const key = "edge/" + edge_id;
    choices.set(key, { edge_id, review_seq });
    select.add(new Option((locale === "zh-CN" ? `返工 ${edge_id} · 审阅 #${review_seq}` : `Rework ${edge_id} · Review #${review_seq}`), key));
  }
  const label = element("label", t("下一步", "Next step"));
  label.append(select);
  return { label, read: () => choices.get(select.value) };
}

function permitsModel(view: WorkflowSnapshot, node: ExecutionNode, native: () => boolean) {
  if (node.kind === "human_gate" || node.model !== undefined) return false;
  const pinned = node.profile_ref;
  const slot = view.graph.profiles.some(({ ref, default_slot }) => default_slot
    && ref.scope === pinned.scope && ref.profile_id === pinned.profile_id && ref.revision === pinned.revision);
  return slot && (node.kind === "star" ? native() : !view.nodes.get(node.node_id)!.task_id);
}

interface DecisionGuard {
  ack: Negotiated;
  current(): boolean;
  generation(): number;
  inputs: ReadonlyMap<string, string>;
  setInput(node: string, text: string): void;
}

function amendments(view: WorkflowSnapshot, native: () => boolean, guard: DecisionGuard) {
  const fields = element("div");
  const editable = () => !!fields.parentElement && guard.current();
  const limits = element("details");
  const entries: { input: HTMLInputElement | HTMLSelectElement; name: string; old: number; max: number;
    set: (args: WorkflowLimitChanges, value: number) => void }[] = [];
  function limit(name: string, old: number, max: number, set: typeof entries[number]["set"]) {
    if (old >= max) return;
    const label = element("label", name + t(" · 当前上限 ", " · Current limit ") + old);
    const input = max === 1024 ? element("input") : element("select");
    label.append(input);
    limits.append(label);
    if (input instanceof HTMLSelectElement) {
      input.add(new Option(t("保持原值", "Keep current"), ""));
      for (let n = old + 1; n <= max; n++) input.add(new Option(String(n), String(n)));
    } else {
      input.autocomplete = "off";
      input.placeholder = (locale === "zh-CN" ? `新上限 ${old + 1}–${max}` : `New limit ${old + 1}–${max}`);
      limits.append(attemptChoices(input, old + 1));
    }
    entries.push({ input, name, old, max, set });
  }
  limits.append(element("summary", t("提高额度（留空沿用原值）", "Raise limits (leave blank to keep current values)")),
    element("p", t("已用次数保留。新一轮恒星和每次行星调用各用一次总尝试额度。",
      "Previous attempts still count. Each new star turn and each planet call uses one attempt.")));
  const { total_attempts, remaining_attempts } = view.state;
  limit(t("总尝试", "Total attempts"), total_attempts + remaining_attempts, 1024, (args, n) => args.max_total_attempts = n);
  for (const { kind, node_id } of view.graph.nodes) {
    if (kind !== "planet") continue;
    const node = view.nodes.get(node_id)!;
    limit(t("行星重试 ", "Planet retries · ") + node_id, node.retries + node.remaining_retries, 8,
      (args, n) => (args.max_retries ??= Object.create(null))[node_id] = n);
  }
  for (const { kind, edge_id } of view.graph.edges) {
    if (kind !== "rework") continue;
    const edge = view.edges.get(edge_id)!;
    limit(t("返工 ", "Rework · ") + edge_id, edge.reworks + edge.remaining_reworks, view.graph.limits.max_reworks_per_edge,
      (args, n) => (args.max_reworks ??= Object.create(null))[edge_id] = n);
  }
  if (entries.length) {
    limits.open = true;
    fields.append(limits);
  }

  const target = element("label", t("下一次尝试", "Next attempt"));
  const select = element("select");
  select.add(new Option(t("只改额度", "Change limits only"), ""));
  function caption(node: ExecutionNode) {
    return (node.kind === "star" ? t("恒星 ", "Star ") : t("行星 ", "Planet ")) + node.node_id
      + (guard.inputs.has(node.node_id) ? t(" · 草稿", " · Draft") : "");
  }
  for (const node of view.graph.nodes) {
    if (node.kind !== "human_gate") {
      select.add(new Option(caption(node), node.node_id));
    }
  }
  target.append(select);
  const overrides = element("div");
  const modelLabel = element("div");
  let model: WorkflowPick | undefined;
  let picker: ReturnType<typeof workflowModelChoice> | undefined;
  const inputLabel = element("label", t("下次输入（可选，最多 128 KiB）", "Next input (optional, up to 128 KiB)"));
  const input = element("textarea");
  input.rows = 3;
  input.autocomplete = "off";
  input.spellcheck = false;
  inputLabel.append(input);
  const note = element("p");
  overrides.hidden = true;
  overrides.append(note, modelLabel, inputLabel);
  fields.append(target, overrides);
  const selected = () => view.graph.nodes.find(n => n.kind !== "human_gate" && n.node_id === select.value);
  let shown: ExecutionNode | undefined;
  input.oninput = () => {
    if (!shown || selected() !== shown || !editable()) return;
    const hadDraft = guard.inputs.has(shown.node_id);
    guard.setInput(shown.node_id, input.value);
    if (hadDraft !== !!input.value) select.options[select.selectedIndex].textContent = caption(shown);
  };
  function selectNode() {
    const node = selected();
    shown = node;
    overrides.hidden = !node;
    picker?.close();
    picker = undefined;
    model = undefined;
    modelLabel.replaceChildren();
    input.value = node ? guard.inputs.get(node.node_id) ?? "" : "";
    if (!node) return;
    modelLabel.hidden = !permitsModel(view, node, native);
    if (!modelLabel.hidden) {
      const clear = choiceButton(t("清除本次指定", "Clear override"));
      clear.hidden = true;
      const current = () => editable() && selected() === node && permitsModel(view, node, native);
      const change = (pick?: WorkflowPick) => {
        if (!current()) return;
        model = pick;
        clear.hidden = !pick;
        picker!.refresh();
        modelLabel.dispatchEvent(new Event("input", { bubbles: true }));
        picker!.focus();
      };
      picker = workflowModelChoice({
        ack: guard.ack, kind: node.kind, view: "running", amend: true, current, generation: guard.generation,
        value: () => model, change, label: t("选择下次模型（可选）", "Choose next model (optional)"),
      });
      clear.onclick = () => change();
      modelLabel.append(picker.root, clear);
    }
    note.textContent = node.model ? t("图中已指定模型，不能通过改参换模。", "The workflow specifies a model for this node. You cannot change it here.")
      : modelLabel.hidden ? t("仅自动分配模型的已核实 Native 恒星和未绑定任务的行星可以换模。",
        "Only verified Native stars and planets without a bound task can switch models. Both must use automatic assignment.")
      : node.kind === "star" ? t("恒星换模只影响新一轮。", "A new star model applies only to the next turn.") : t("行星首次绑定后将沿用该模型。", "A planet keeps its model after the first binding.");
  }
  select.onchange = selectNode;
  // Entering Adjust parameters is explicit. Recover only the last edited
  // input target, leaving limits and the model at their original defaults.
  const last = [...guard.inputs.keys()].at(-1);
  if (last) {
    select.value = last;
    selectNode();
  }

  function read(): WorkflowAmendment | string {
    const args: WorkflowLimitChanges = {};
    for (const entry of entries) {
      const { value } = entry.input;
      if (!value && !entry.input.validity.badInput) continue;
      const n = Number(value);
      if (!/^[1-9]\d*$/.test(value) || n <= entry.old || n > entry.max) {
        return (locale === "zh-CN"
          ? `${entry.name} 请填 ${entry.old + 1}–${entry.max} 的整数，或留空。`
          : `${entry.name} · Enter an integer from ${entry.old + 1} to ${entry.max} or leave blank.`);
      }
      entry.set(args, n);
    }
    const node = selected();
    if (node !== shown) return t("请重新核对目标节点。", "Check the target node again.");
    if (!node) return Object.keys(args).length ? args : t("请提高额度，或选择节点修改下次输入或模型。", "Raise a limit or choose a node to change its next input or model.");
    const node_id = node.node_id;
    const text = input.value;
    if (text && (/[\uD800-\uDFFF]/u.test(text) || !/\P{White_Space}/u.test(text)
      || encoder.encode(text).length > 128 * 1024)) return t("下次输入须为非空白 UTF-8 文本，最多 128 KiB。", "Next input must be nonblank UTF-8 text up to 128 KiB.");
    const ref = model?.model;
    if (!ref) return text ? { ...args, node_id, input: text } : Object.keys(args).length ? args
      : t("请提高额度，或填写下次输入或模型。", "Raise a limit or enter the next input or model.");
    if (!permitsModel(view, node, native)) return t("当前节点不能更换模型。", "This node cannot switch models.");
    if (!validAmendmentModel(ref)) {
      return t("请填写完整的 provider/model，斜杠两侧不能留空或带首尾空白。",
        "Enter the full provider/model reference. Both parts are required and must have no leading or trailing spaces.");
    }
    return text ? { ...args, node_id, input: text, model: ref } : { ...args, node_id, model: ref };
  }
  function verifyModel(current: () => boolean) {
    const node = selected();
    return !model || !!node && permitsModel(view, node, native)
      && verifyWorkflowModels(guard.ack, "running", current, [{ kind: node.kind, pick: model }], true);
  }
  return { fields, input, read, verifyModel };
}

export function decisionEditor(
  view: WorkflowSnapshot, pending: Decision, native: () => boolean,
  guard: DecisionGuard,
) {
  const body = element("div");
  const label = element("label", t("处理挂起决策", "Handle pending decision"));
  const action = element("select");
  action.add(new Option(t("请选择操作", "Choose an action"), ""));
  for (const key of pending.actions) action.add(new Option(decisionLabels[key], key));
  label.append(action);
  const options = element("div");
  body.append(label, options);
  let chosen: WorkflowDecisionAction | undefined;
  let amend: ReturnType<typeof amendments> | undefined;
  let build: () => WorkflowDecision | string;
  function selectAction() {
    amend = undefined;
    options.replaceChildren();
    chosen = pending.actions.find(key => key === action.value);
    switch (chosen) {
      case "continue":
        options.append(element("p", t("保留已用次数和有效结果，重新准入一轮恒星监督。",
          "Keep used attempts and valid results. Recheck eligibility for another turn of star supervision.")));
        build = () => ({ action: "continue", args: {} });
        break;
      case "terminate":
        options.append(element("p", t("终止后无法恢复此实例，也不会启动新一轮。", "Terminating this instance is irreversible. No new turn will start."), "control-warning"));
        build = () => ({ action: "terminate", args: {} });
        break;
      case "redirect": {
        const target = redirects(view);
        options.append(target.label, element("p", t("人工门仍需审批。返工仅在实际获准时扣次并使旧结果失效。",
          "Human gates still require approval. Only approved rework counts against the limit and invalidates earlier results.")));
        build = () => {
          const args = target.read();
          return args ? { action: "redirect", args } : t("请选择下一步。", "Choose the next step.");
        };
        break;
      }
      case "amend": {
        const editor = amend = amendments(view, native, guard);
        options.append(editor.fields);
        build = () => {
          const args = editor.read();
          return typeof args === "string" ? args : { action: "amend", args };
        };
      }
    }
  }
  action.onchange = selectAction;
  function read() {
    return chosen && action.value === chosen && pending.actions.includes(chosen) ? build() : t("请选择操作。", "Choose an action.");
  }
  return {
    body, read, label: () => chosen ? decisionLabels[chosen] : "",
    adjust() {
      if (chosen !== "amend") {
        action.value = "amend";
        selectAction();
      }
      if (guard.inputs.size) amend!.input.scrollIntoView({ block: "nearest" });
      else (options.querySelector<HTMLElement>("input, select") ?? action).focus();
    },
    terminating: () => action.value === "terminate",
    verifyModel: (current: () => boolean) => amend?.verifyModel(current) ?? true,
  };
}
