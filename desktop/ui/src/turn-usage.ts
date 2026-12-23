import { statusNames } from "./agent-mark";
import { turn_usage } from "./bridge";
import { handoffHistory } from "./handoff-history";
import { effortLabel } from "./effort";
import { locale, t } from "./i18n";
import type { ThreadSession } from "./session";
import { attemptStart, taskLabel, turnStart } from "./task-labels";
import { element, handoffBinding, handoffStatus } from "./turn";
import { continuesUsage } from "./turn-usage-wire";
import { tokens, type BridgeError, type TurnUsagePage, type TurnUsageRow,
  type TurnUsageSelection, type TurnUsageSummary } from "./types";
import { costLines, percent, purposeLabels, tokenLabels, usageChart, usageRates } from "./usage-display";

const unknown = t("未知", "Unknown");
const number = (value: string) => BigInt(value).toLocaleString(locale);

function field(list: HTMLElement, label: string, value: string) {
  const pair = element("div");
  pair.append(element("dt", label), element("dd", value));
  list.append(pair);
}

function describeSelection(list: HTMLElement, s: TurnUsageSelection) {
  field(list, t("后端", "Driver"), s.driver);
  field(list, t("实例", "Instance"), s.provider_id);
  field(list, t("选择引用", "Selected model"), s.model_ref);
  field(list, t("职责", "Role"), s.role);
  field(list, t("推理强度", "Effort"), s.effort ? effortLabel(s.driver, s.effort) : unknown);
}

function metrics(s: TurnUsageSummary) {
  const host = element("div", "", "turn-metrics");
  const calls = number(s.calls);
  const reported = number(s.usage_reported_calls);
  const samples = number(s.cache_sample_calls);
  const denominator = BigInt(s.cache_sample_denominator_tokens);
  const rate = denominator ? percent(BigInt(s.cache_sample_read_tokens), denominator) : unknown;
  host.append(element("p", t("调用 " + calls + " · 上报用量 " + reported + " · 缓存样本 " + samples,
    "Calls " + calls + " · Usage reported " + reported + " · Cache samples " + samples)));
  const table = element("table");
  const header = element("tr");
  header.append(element("th", "Token"), element("th", t("已报小计", "Reported")),
    element("th", t("有值 / 调用", "Known / Calls")));
  table.append(header);
  for (const key of tokens) {
    const row = element("tr");
    const name = element("th", tokenLabels[key]);
    name.scope = "row";
    const value = s[key];
    const count = s[`${key}_calls`];
    row.append(name, element("td", value === null ? unknown : number(value)), element("td", number(count) + " / " + calls));
    table.append(row);
  }
  host.append(table, element("p", t("加权缓存命中率 ", "Weighted cache hit rate ") + rate
    + (denominator ? " · " + number(s.cache_sample_read_tokens) + " / " + number(s.cache_sample_denominator_tokens) : "")));
  if (s.unsplit_prompt_calls !== "0") host.append(element("p", t("含缓存的输入未拆分，无法区分未缓存输入与缓存读。涉及调用 ",
    "Input includes cache without a breakdown. Uncached input and cache reads are unknown for these calls · ") + number(s.unsplit_prompt_calls)));
  return host;
}

function reportedTotal(s: TurnUsageSummary) {
  if (s.total_tokens === null) return unknown;
  return number(s.total_tokens) + (s.total_tokens_calls === s.calls ? "" : t("（部分）", " (partial)"));
}

function overview(page: TurnUsagePage) {
  const view = element("div", "", "turn-usage-summary");
  const list = element("dl", "", "fields");
  const { start_seq, head_seq, handoff_state, state, selection, summary } = page;
  field(list, t("轮次状态", "Turn status"), statusNames[state]);
  field(list, turnStart, "#" + start_seq);
  if (handoff_state) field(list, t("交接", "Handoff"), handoffBinding(handoff_state));
  describeSelection(list, selection);
  const totals = element("div", "", "turn-usage-totals");
  totals.append(element("span", t("调用 ", "Calls ") + number(summary.calls)),
    element("strong", t("已报总 Token ", "Reported total tokens ") + reportedTotal(summary)));
  for (const [label, value, coverage] of costLines(summary)) {
    totals.append(element("span", label + " " + value + (coverage ? " · " + coverage : "")));
  }
  const detail = metrics(summary);
  detail.append(element("p", t("Token 小计只含已上报的字段。未知不计作零，仅上报费用也可能没有 Token。只有未上报费用且能核对价格和用量的直连调用才有估算。",
      "Subtotals include only reported values for each token field. Missing counts stay unknown, even if costs were reported. Estimates cover direct calls with known rates and usage but no reported cost.")),
    element("p", t("按任务 ID 和尝试起始序号核对规则。实例指提供方 ID，调用记录不能证明实际账号、底层模型、交接签收或执行成功。",
      "Match rule sources by task ID and attempt start. Instance means provider ID. Calls cannot verify the account, underlying model, handoff or success.")));
  view.append(element("strong", t("主任务生效绑定 · 截至 #", "Active main task binding · As of #") + head_seq),
    list, element("strong", t("整轮用量（含子任务与辅助调用）", "Turn usage including subtasks and auxiliary calls")),
    totals, usageChart(usageRates(summary), detail), detail);
  return view;
}

function attempt(row: TurnUsageRow, page: TurnUsagePage, previous: TurnUsageRow | undefined) {
  const { task_id, admission_seq, start_seq, parent_task_id, parent_admission_seq, selection, call, summary } = row;
  const root = task_id === page.tree_id;
  const auxiliary = row.scope === "auxiliary";
  const view = element("details");
  const scope = auxiliary ? t("辅助调用", "Auxiliary call") : row.scope === "official"
    ? t("官方 Agent · 内部调用不可拆分", "Official agent · Internal calls inseparable") : t("原生 Agent · 模型调用", "Native agent · Model calls");
  const source = taskLabel(page.tree_id, task_id, admission_seq);
  const switched = previous?.admission_seq === admission_seq && previous.start_seq !== start_seq;
  const title = element("summary");
  const purpose = auxiliary && call?.purpose === "workflow" ? t("只读补查", "Read-only follow-up")
    : call && (root || call.purpose !== "subtask") && purposeLabels[call.purpose];
  const stage = !start_seq ? t("已准入，未启动", "Admitted, no start")
    : !call ? t("已启动，无调用记录", "Started, no recorded calls")
      : t("调用 ", "Calls ") + number(summary.calls);
  title.append(element("strong", [source,
    switched && t("角色候选切换", "Role candidate switch"), auxiliary && scope, purpose].filter(Boolean).join(" · ")),
    element("bdi", selection?.model_ref ?? call!.model_ref),
    element("span", stage + (call ? " · " + t("总 Token ", "Total tokens ") + reportedTotal(summary) : "")));
  const list = element("dl", "", "fields");
  field(list, t("计量范围", "Scope"), scope);
  field(list, t("任务 ID", "Task ID"), task_id);
  if (parent_task_id) {
    field(list, t("父任务", "Parent task"), taskLabel(page.tree_id, parent_task_id, parent_admission_seq));
    field(list, t("父任务 ID", "Parent task ID"), parent_task_id);
  }
  if (start_seq && (!root || start_seq !== admission_seq)) field(list, attemptStart, "#" + start_seq);
  if (selection) {
    if (root && (page.handoff_state === "pending" || page.handoff_state === "unconfirmed")) {
      field(list, t("接手方", "Handoff target"), handoffStatus[page.handoff_state]);
    }
    describeSelection(list, selection);
  }
  if (call) {
    field(list, t("首次模型调用", "First model call"), "#" + row.first_call_seq);
    if (auxiliary) field(list, t("调用实例", "Call instance"), call.provider_id);
    field(list, t("调用引用", "Call reference"), call.model_ref);
    field(list, t("记录的模型 ID", "Recorded model ID"), call.model_id);
    for (const [label, value, coverage] of costLines(summary)) field(list, label, value + " · " + coverage);
  }
  view.append(title, list);
  if (call) view.append(metrics(summary));
  return view;
}

// Only an explicit refresh takes a new head. In-flight stream events never
// advance the page cursor or change which turn owns an older inspection.
export function usageReader(session: ThreadSession, run: string, start: string | undefined, visible: () => boolean,
  history?: { head: string | undefined; loaded: () => void }) {
  const { selectedTree: tree, workspace, generation } = session;
  const host = element("section", "", "turn-usage");
  const refresh = element("button", t("查看模型与用量", "View models and usage"), "quiet");
  const more = element("button", t("加载更多记录", "Load more records"), "quiet");
  more.hidden = true;
  const status = element("p");
  status.setAttribute("role", "status");
  const head = element("div");
  const records = element("div");
  host.append(refresh, status, head, records, more);
  let last: TurnUsagePage | undefined;
  let initialHead = history?.head;
  let reading = false;

  async function read(append: boolean) {
    if (reading || !host.isConnected || !visible() || generation !== session.generation
      || workspace !== session.workspace || tree !== session.selectedTree) return;
    const { connection, root } = session;
    const available = () => session.allows("turn_usage") && session.supports("core") && !session.isRemoved(tree)
      && !session.deleteBlocked && session.root?.tree_id === tree && (!!history || session.root.run_id === run);
    if (connection.status !== "connected" || !root || !available()) {
      status.textContent = t("此连接无法读取用量，请重新连接后重查。", "Usage unavailable. Reconnect and try again.");
      return;
    }
    const key = session.directoryKey(workspace);
    const previous = append ? last : undefined;
    const head_seq = previous?.head_seq ?? initialHead ?? root.head_seq;
    initialHead = undefined;
    const offset = previous?.next_offset ?? "0";
    const sameView = () => host.isConnected && visible() && session.connection === connection && available()
      && generation === session.generation && workspace === session.workspace && key === session.directoryKey(workspace)
      && tree === session.selectedTree;
    const current = () => sameView() && (!append || previous === last && previous?.next_offset === offset);
    reading = true;
    status.textContent = t("正在核对用量…", "Checking usage…");
    for (const button of [refresh, more]) button.setAttribute("aria-disabled", "true");
    try {
      const page = await turn_usage({ ack: connection.negotiated, current, params: { workspace, tree_id: tree, run_id: run, head_seq, offset } });
      if (!current()) return;
      if (start && page.start_seq !== start || previous && !continuesUsage(previous, page)) throw { code: "invalid_result" };
      const added = page.rows.map((row, i) => attempt(row, page, i ? page.rows[i - 1] : previous?.rows.at(-1)));
      if (!append) {
        head.replaceChildren(overview(page));
        records.replaceChildren();
        history?.loaded();
        if (history) handoffHistory.get(session)?.usage(page);
        refresh.textContent = t("重新核对用量", "Refresh usage");
      }
      records.append(...added);
      status.textContent = t("已读记录 ", "Records loaded ") + number(String(BigInt(offset) + BigInt(added.length)))
        + (page.next_offset ? t(" · 还有更多", " · More available") : t(" · 已读完", " · End of records"));
      last = page;
      if (document.activeElement === more) added[0].querySelector("summary")!.focus();
      more.hidden = !page.next_offset;
    } catch (error) {
      if (!current()) return;
      status.textContent = (error as BridgeError)?.code === "invalid_cursor"
        ? t("该页已失效，请重新核对本轮用量。", "This page expired. Refresh turn usage.")
        : t("用量记录读取失败，请重试。", "Could not read usage. Try again.");
      if (last) status.textContent += t(" 仍显示上次核对结果。", " Showing the last verified snapshot.");
    } finally {
      reading = false;
      for (const button of [refresh, more]) button.removeAttribute("aria-disabled");
      if (!sameView()) status.textContent = "";
    }
  }
  refresh.onclick = () => void read(false);
  more.onclick = () => { if (last?.next_offset) void read(true); };
  return host;
}
