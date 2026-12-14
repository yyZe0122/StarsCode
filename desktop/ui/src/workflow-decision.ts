import { t, locale } from "./i18n";
import { element } from "./turn";
import type {
  ExecutionNode, WorkflowAmendment, WorkflowDecision, WorkflowDecisionAction,
  WorkflowLimitChanges, WorkflowPending, WorkflowRedirect,
} from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";

export const decisionLabels = { continue: t("继续", "Continue"), redirect: t("重定向", "Redirect"), amend: t("改参后继续", "Apply changes and continue"), terminate: t("终止实例", "Terminate instance") };
const encoder = new TextEncoder();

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

function amendments(view: WorkflowSnapshot, native: () => boolean) {
  const fields = element("div");
  const limits = element("details");
  const entries: { input: HTMLInputElement; name: string; old: number; max: number;
    set: (args: WorkflowLimitChanges, value: number) => void }[] = [];
  function limit(name: string, old: number, max: number, set: typeof entries[number]["set"]) {
    if (old >= max) return;
    const label = element("label", name + t(" · 当前上限 ", " · Current limit ") + old);
    const input = element("input");
    input.inputMode = "numeric";
    input.autocomplete = "off";
    input.placeholder = (locale === "zh-CN" ? `新上限 ${old + 1}–${max}` : `New limit ${old + 1}–${max}`);
    label.append(input);
    limits.append(label);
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
      (args, n) => (args.max_retries ??= {})[node_id] = n);
  }
  for (const { kind, edge_id } of view.graph.edges) {
    if (kind !== "rework") continue;
    const edge = view.edges.get(edge_id)!;
    limit(t("返工 ", "Rework · ") + edge_id, edge.reworks + edge.remaining_reworks, view.graph.limits.max_reworks_per_edge,
      (args, n) => (args.max_reworks ??= {})[edge_id] = n);
  }
  if (entries.length) {
    limits.open = true;
    fields.append(limits);
  }

  const target = element("label", t("下一次尝试", "Next attempt"));
  const select = element("select");
  select.add(new Option(t("只改额度", "Change limits only"), ""));
  for (const node of view.graph.nodes) {
    if (node.kind !== "human_gate") {
      select.add(new Option((node.kind === "star" ? t("恒星 ", "Star ") : t("行星 ", "Planet ")) + node.node_id, node.node_id));
    }
  }
  target.append(select);
  const overrides = element("div");
  const modelLabel = element("label", t("完整模型引用（可选）", "Full model reference (optional)"));
  const model = element("input");
  model.placeholder = "provider/model";
  const inputLabel = element("label", t("下次输入（可选，最多 128 KiB）", "Next input (optional, up to 128 KiB)"));
  const input = element("textarea");
  input.rows = 3;
  model.autocomplete = input.autocomplete = "off";
  model.spellcheck = input.spellcheck = false;
  modelLabel.append(model);
  inputLabel.append(input);
  const note = element("p");
  overrides.hidden = true;
  overrides.append(note, modelLabel, inputLabel);
  fields.append(target, overrides);
  const selected = () => view.graph.nodes.find(n => n.kind !== "human_gate" && n.node_id === select.value);
  select.onchange = () => {
    const node = selected();
    overrides.hidden = !node;
    model.value = input.value = "";
    if (!node) return;
    modelLabel.hidden = !permitsModel(view, node, native);
    note.textContent = node.model ? t("图中已指定模型，不能通过改参换模。", "The workflow specifies a model for this node. You cannot change it here.")
      : modelLabel.hidden ? t("仅已核实的 Native 默认槽恒星、未绑定任务的默认槽行星可以换模。",
        "Only verified Native stars and planets without a bound task can switch models. Both must use the default slot.")
      : node.kind === "star" ? t("恒星换模只影响新一轮。", "A new star model applies only to the next turn.") : t("行星首次绑定后将沿用该模型。", "A planet keeps its model after the first binding.");
  };

  function read(): WorkflowAmendment | string {
    const args: WorkflowLimitChanges = {};
    for (const entry of entries) {
      const { value } = entry.input;
      if (!value) continue;
      const n = Number(value);
      if (!/^[1-9]\d*$/.test(value) || n <= entry.old || n > entry.max) {
        return (locale === "zh-CN"
          ? `${entry.name} 请填 ${entry.old + 1}–${entry.max} 的整数，或留空。`
          : `${entry.name} · Enter an integer from ${entry.old + 1} to ${entry.max} or leave blank.`);
      }
      entry.set(args, n);
    }
    const node = selected();
    if (!node) return Object.keys(args).length ? args : t("请提高额度，或选择节点修改下次输入或模型。", "Raise a limit or choose a node to change its next input or model.");
    const node_id = node.node_id;
    const text = input.value;
    if (text && (/[\uD800-\uDFFF]/u.test(text) || !/\P{White_Space}/u.test(text)
      || encoder.encode(text).length > 128 * 1024)) return t("下次输入须为非空白 UTF-8 文本，最多 128 KiB。", "Next input must be nonblank UTF-8 text up to 128 KiB.");
    const ref = model.value;
    if (!ref) return text ? { ...args, node_id, input: text } : t("请选择只改额度，或填写下次输入或模型。", "Choose “Change limits only” or enter the next input or model.");
    if (!permitsModel(view, node, native)) return t("当前节点不能更换模型。", "This node cannot switch models.");
    const slash = ref.indexOf("/");
    if (slash < 1 || /[\uD800-\uDFFF]/u.test(ref)
      || [ref.slice(0, slash), ref.slice(slash + 1)].some(part => !part || /^\p{White_Space}|\p{White_Space}$/u.test(part))) {
      return t("请填写完整的 provider/model，斜杠两侧不能留空或带首尾空白。",
        "Enter the full provider/model reference. Both parts are required and must have no leading or trailing spaces.");
    }
    return text ? { ...args, node_id, input: text, model: ref } : { ...args, node_id, model: ref };
  }
  return { fields, read };
}

export function decisionEditor(
  view: WorkflowSnapshot, pending: Extract<WorkflowPending, { kind: "needs_decision" }>, native: () => boolean,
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
  let build: () => WorkflowDecision | string;
  action.onchange = () => {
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
        const editor = amendments(view, native);
        options.append(editor.fields);
        build = () => {
          const args = editor.read();
          return typeof args === "string" ? args : { action: "amend", args };
        };
      }
    }
  };
  function read() {
    return chosen && action.value === chosen && pending.actions.includes(chosen) ? build() : t("请选择操作。", "Choose an action.");
  }
  return { body, read };
}
