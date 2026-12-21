import { turn_rules } from "./bridge";
import { effortLabel } from "./effort";
import { locale, t } from "./i18n";
import type { ThreadSession } from "./session";
import { attemptStart, taskLabel, turnStart } from "./task-labels";
import { element, handoffBinding } from "./turn";
import type { RuleRecord } from "./turn-rule-wire";
import type { CandidateNotice, RootHistoryRecord, RuleLevel } from "./types";
import { currentContext } from "./workspace-status";
import "./turn-review.css";

const unknown = t("未知", "Unknown");
const levels: Record<RuleLevel | "turn", string> = {
  global: t("全局默认", "Global default"), "global/provider": t("全局提供方", "Global provider"),
  "global/model": t("全局模型", "Global model"), "global/role": t("全局职责", "Global role"),
  profile: t("角色模板", "Role profile"), turn: t("本轮临时提示词", "Turn prompt"),
  project: t("项目默认", "Project default"), "project/provider": t("项目提供方", "Project provider"),
  "project/model": t("项目模型", "Project model"), "project/role": t("项目职责", "Project role"),
};
const states = {
  applied: t("已应用", "Applied"), prepared: t("已准备", "Prepared"),
  empty: t("空规则", "Empty rules"), unrecorded: t("未记录", "Not recorded"),
};

function recordView(record: RuleRecord, tree: string, first: boolean) {
  const { task_id, start_seq, state, rules } = record;
  const view = element("article");
  const start = first ? turnStart : attemptStart;
  view.append(element("strong", [taskLabel(tree, task_id), start + " #" + start_seq, states[state]].join(" · ")),
    element("code", task_id));
  if (!rules) return view;
  const { sources, overrides, truncated, bytes, delivery } = rules;
  view.append(element("p", [delivery.method === "driver_input" ? t("驱动输入", "Driver input") : t("原生系统提示词", "Native system prompt"),
    truncated ? t("已截断", "Truncated") : t("未截断", "Not truncated"),
    bytes.toLocaleString(locale) + t(" 字节", " bytes")].join(" · ")));
  const list = element("ol");
  for (const { level, file, kept_runes, merged_runes, profile_ref: ref } of sources) {
    const row = element("li");
    row.append(element("strong", levels[level]), element("code", file));
    if (ref) row.append(element("bdi", ref.scope + " · " + ref.profile_id), element("code", ref.revision));
    row.append(element("span", t(`合并 ${merged_runes} 字 · 保留 ${kept_runes} 字`,
      `Merged ${merged_runes} characters · Kept ${kept_runes}`)));
    list.append(row);
  }
  view.append(list);
  for (const { name, from, to, cleared } of overrides) {
    view.append(element("p", (cleared ? t("清除", "Cleared") : t("覆盖", "Overridden"))
      + " · " + name + " · " + levels[from] + " → " + levels[to]));
  }
  if (!overrides.length) view.append(element("p", t("无命名块覆盖", "No named overrides")));
  view.append(element("code", "SHA-256 " + rules.sha256));
  return view;
}

// Each inspection owns its own cursor. Detached views never receive pages,
// even if a user has already reopened the same tree and turn.
export function ruleReader(session: ThreadSession, run: string, start: string | undefined, visible: () => boolean) {
  const { workspace, selectedTree: tree, generation } = session;
  const host = element("section", "", "turn-rules");
  const records = element("div");
  const status = element("p");
  status.setAttribute("role", "status");
  const next = element("button", t("查看规则来源", "View rule sources"), "quiet");
  const reload = element("button", t("重新核对", "Refresh"), "quiet");
  const tools = element("div", "", "line");
  tools.append(next, reload);
  reload.hidden = true;
  host.append(tools, status, records, element("p", t("按任务与起始序号列出。投递记录无法证明模型遵循了规则。",
    "Listed by task and start sequence. Delivery does not establish that the model followed these rules.")));
  let after = "0";
  let reading = false;
  async function read(reset: boolean) {
    const { connection } = session;
    if (reading || !host.isConnected || !visible() || workspace !== session.workspace
      || generation !== session.generation || tree !== session.selectedTree) return;
    if (connection.status !== "connected" || !session.allows("turn_rules")) {
      status.textContent = t("此连接无法读取规则，请重新连接后重查。", "Rule lookup unavailable. Reconnect and try again.");
      return;
    }
    const key = session.directoryKey(workspace);
    const current = () => host.isConnected && visible() && session.connection === connection
      && session.allows("turn_rules") && generation === session.generation && tree === session.selectedTree
      && workspace === session.workspace && key === session.directoryKey(workspace) && !session.isRemoved(tree);
    if (reset) {
      records.replaceChildren();
      after = "0";
      next.hidden = false;
    }
    // Keep keyboard focus on the cursor control while a page is in flight.
    reading = true;
    for (const button of [next, reload]) button.setAttribute("aria-disabled", "true");
    status.textContent = t("正在核对规则…", "Checking rule sources…");
    try {
      const record = await turn_rules({ ack: connection.negotiated, current, params: {
        tree_id: tree, run_id: run, after_seq: after,
      } });
      if (!current()) return;
      reload.hidden = false;
      if (!record) {
        status.textContent = after === "0" ? t("没有起始记录。", "No starts recorded.") : t("已读完。", "End of records.");
        if (document.activeElement === next) reload.focus();
        next.hidden = true;
        return;
      }
      if (after === "0" && start && start !== record.start_seq) throw { code: "invalid_result" };
      records.append(recordView(record, tree, after === "0"));
      after = record.start_seq;
      next.textContent = t("下一条记录", "Next record");
      status.textContent = t(`已读取到 #${after}`, `Read through #${after}`);
    } catch {
      if (current()) {
        next.textContent = t("重查此页", "Retry page");
        status.textContent = t("规则记录读取失败。", "Could not read rule records.");
      }
    } finally {
      reading = false;
      for (const button of [next, reload]) button.removeAttribute("aria-disabled");
      if (!current() && host.isConnected) status.textContent = "";
    }
  }
  next.onclick = () => void read(false);
  reload.onclick = () => void read(true);
  return host;
}

function field(list: HTMLElement, name: string, text: string) {
  const pair = [element("dt", name), element("dd", text || unknown)];
  list.append(...pair);
  return pair;
}

export function liveFacts(session: ThreadSession) {
  const root = session.root!;
  const { selection, effort, handoff_state } = root;
  const facts = element("dl", "", "fields");
  field(facts, t("依据", "Source"), (session.caughtUp ? "" : t("上次同步 · ", "Last sync · "))
    + (handoff_state ? handoffBinding(handoff_state) : t("本轮生效绑定", "Active turn binding")));
  field(facts, turnStart, "#" + root.start_seq);
  field(facts, t("职责", "Role"), selection.role);
  field(facts, t("推理强度", "Effort"), (effort ? effortLabel(selection.driver, effort) : unknown)
    + (root.effort_locked ? t(" · 已锁定", " · Locked") : ""));
  const context = currentContext(session);
  field(facts, t("上下文占用", "Context used"), context
    ? context.used.toLocaleString(locale) + " / " + context.windowSize.toLocaleString(locale) + " tokens" : unknown);
  field(facts, t("统计范围", "Usage scope"), t("上下文占用、实例配额和模型或角色汇总均独立于本轮用量。",
    "Context size, instance quotas, model totals and role totals are separate from turn usage."));
  return facts;
}

export function pastFacts(facts: HTMLElement, rows: RootHistoryRecord[]) {
  // A profile decision is evidence of a selection at that sequence, not
  // of the final binding or the role that the user has configured today.
  const selected = rows.flatMap(row => {
    const notice: CandidateNotice | undefined = row.candidate;
    const step = notice?.steps.at(-1);
    return step?.reason === "selected" ? [{ seq: row.seq, step }] : [];
  });
  const placeholders: HTMLElement[] = [];
  if (!selected.length) {
    placeholders.push(...field(facts, t("模型", "Model"), unknown));
    placeholders.push(...field(facts, t("推理强度", "Effort"), unknown));
  }
  for (const { seq, step } of selected) {
    field(facts, t("模板选模", "Profile choice") + " #" + seq, step.driver + " · " + step.model);
    field(facts, t("推理强度", "Effort"), step.effort ? effortLabel(step.driver, step.effort) : unknown);
  }
  placeholders.push(...field(facts, t("职责", "Role"), unknown));
  return () => placeholders.forEach(node => node.remove());
}
