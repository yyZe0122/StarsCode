import { read_shared_context, update_shared_context, type WriteGuard } from "./bridge";
import { iconButton } from "./star-icons";
import { choiceButton, createChoice } from "./choice";
import { t } from "./i18n";
import { taskLabel } from "./task-labels";
import { loadedTurns } from "./output";
import type { ThreadSession } from "./session";
import { withSkips } from "./shared-wire";
import { maxContextRefs } from "./types";
import { element, writeError } from "./turn";
import type {
  HandoffContext, HandoffPlan, ReadSharedContextParams, RootView, SharedContextItem,
  SharedContextTarget, UpdateSharedContextParams,
} from "./types";
import "./shared-context.css";

const kinds = {
  input: t("用户要求", "Request"), steer: t("引导", "Guidance"), reply: t("历史发言", "Assistant statement"),
  tool: t("工具证据", "Tool evidence"), child: t("子任务结果", "Subtask result"),
};
type Op = UpdateSharedContextParams["op"];
const edits: Record<Op, [string, string]> = {
  pin: [t("固定", "Pin"), t("优先选用，不会将发言确认为决定。", "Prioritize this source without confirming a decision.")],
  unpin: [t("取消固定", "Unpin"), t("恢复按内容和时间选取。", "Return this source to normal ranking.")],
  confirm: [t("确认为决定", "Confirm decision"), t("将这条记录作为你确认的决定共享。", "Share this source as a decision you confirmed.")],
  correct: [t("更正", "Correct"), t("以新文字替换整条资料的所有片段并确认。最多 4 KiB，不改变原对话。", "Replace all fragments of this source with your confirmed text, up to 4 KiB. Original chat stays intact.")],
  exclude: [t("整条对话排除", "Exclude across chat"), t("对所有目标隐藏整条资料，直到你恢复。", "Hide the entire source from all targets until you restore it.")],
  restore: [t("恢复共享", "Restore"), t("解除整条对话的排除。特定目标的排除仍需在预览中选回。", "Lift the chat-wide exclusion. Re-include target exclusions separately in the preview.")],
  withdraw: [t("永久撤回", "Withdraw permanently"), t("所有目标均无法再查回。可能收到过这条资料的线程将无法复用，已交付的外部副本无法删除。此操作不可撤销。", "All targets lose access. Threads that may have received it cannot be reused. Copies already delivered cannot be erased. This is permanent.")],
};

// A request can outlive both the confirmation and the context browser.
// Keep no draft or excerpt in this registry.
const writes = new Map<string, { workspace: string; notice: HTMLElement }>();

export function sharedUpdateBlockers() {
  return [...writes].map(([tree, { workspace, notice }]) => ({ location: workspace + " · " + tree,
    target: { kind: "receipts" as const, workspace, tree, row: () => notice },
    reason: t("请等待共享资料回执，结果未知时在原会话的「通知与回执」中核实。",
      "Wait for the shared context receipt or verify it in the original conversation’s Notifications and receipts.") }));
}

export function updateSharedReceipts(session: ThreadSession) {
  for (const [tree, record] of writes) {
    if (session.isRemoved(tree)) {
      writes.delete(tree);
      record.notice.remove();
    } else record.notice.hidden = tree !== session.selectedTree || record.workspace !== session.workspace;
  }
}

function offerUnlock(session: ThreadSession, tree: string, instance: string, notice: HTMLElement) {
  const unlock = choiceButton(t("已核实原请求，解除锁定", "I verified the original request · Unlock"));
  unlock.onclick = () => {
    const record = writes.get(tree);
    if (record?.notice !== notice || session.selectedTree !== tree || session.workspace !== record.workspace) return;
    writes.delete(tree);
    notice.remove();
    document.getElementById("activity-trigger")!.focus({ preventScroll: true });
  };
  notice.append(element("code", instance + " · " + tree), unlock);
}

type PlanView = {
  target: SharedContextTarget;
  overrides: import("./turn").TurnOverrides;
  plan: HandoffPlan;
  context: HandoffContext;
  onChange(context: HandoffContext): void;
};

export function sharedBrowser(session: ThreadSession, root: RootView, guard: WriteGuard, view?: PlanView) {
  const section = element("section", "", "shared-browser");
  const { ack } = guard;
  const { workspace } = session;
  const scope = { workspace, tree_id: root.tree_id };
  const form = element("form", "", "shared-filters");
  const list = element("div", "", "shared-list");
  const feedback = element("p", "", "feedback");
  feedback.setAttribute("role", "status");
  const more = choiceButton(t("加载更多", "Load more"));
  const search = iconButton(element("button"), "search", t("查找共享资料", "Search shared context"));
  more.hidden = true;
  const summary = element("p");
  let run = "";
  let request: ReadSharedContextParams | undefined;
  let writing = false;
  let pinning = false;
  const pinButtons = new Map<string, (pinned: boolean) => void>();
  let next = "";
  let currentEdit: HTMLElement | undefined;
  const seen = new Set<string>();
  const initial = view && withSkips(view.context, view.plan);
  const include = new Set(initial?.include);
  const exclude = new Set(initial?.exclude);
  const current = () => section.isConnected && guard.current();
  const choose = createChoice({
    label: t("已加载轮次", "Loaded turns"),
    value: () => run, current,
    items: () => [{ value: "", label: t("全部轮次", "All turns") }, ...loadedTurns(session, true)],
    onPick(value) { run = value; void read(); },
  });

  function filter(label: string) {
    const input = element("input");
    input.type = "search";
    input.placeholder = label;
    input.setAttribute("aria-label", label);
    input.spellcheck = false;
    input.autocomplete = "off";
    input.oninput = clear;
    return input;
  }
  const path = filter(t("项目相对路径，使用 /", "Exact relative path with /"));
  const keyword = filter(t("摘录关键词", "Excerpt keyword"));
  form.append(choose.root, path, keyword, search);
  form.onsubmit = e => { e.preventDefault(); void read(); };
  more.onclick = () => { if (next) void read(next); };
  const description = view
    ? t("选入或排除单个片段。目标签收后排除持续生效，只有显式选回才会再发。全局排除需先在会话 ⋯ 菜单的「管理本对话共享内容」中恢复。",
      "Choose individual fragments. After delivery, exclusions remain for this target until re-included. Restore chat-wide exclusions first under ⋯ → Manage shared context for this chat.")
    : t("操作影响本对话所有目标，作用于整个来源。已排除项仅保留恢复标记，不能用路径或关键词找到。",
      "Changes apply to the whole source for all targets in this chat. Excluded items only have restore markers and cannot match a path or keyword.");
  section.append(element("p", description), form, summary, feedback, list, more);

  function clear() {
    request = undefined;
    seen.clear();
    pinButtons.clear();
    list.replaceChildren();
    next = "";
    more.hidden = true;
    feedback.textContent = "";
  }

  async function read(cursor = "") {
    if (!current() || writing) return;
    if (!cursor) clear();
    const params = { ...scope, head_seq: root.head_seq, ...(view && { target: view.target, ...view.overrides }),
      ...(run && { run_id: run }), ...(path.value && { path: path.value }), ...(keyword.value.trim() && { keyword: keyword.value }),
      ...(cursor && { cursor }) };
    request = params;
    const valid = () => current() && request === params && !writing;
    feedback.textContent = t("正在读取资料…", "Loading context…");
    more.disabled = true;
    try {
      const page = await read_shared_context({ params, ack, current: valid });
      if (!valid()) return;
      if (page.items.some(i => seen.has(i.ref))) throw { code: "invalid_result" };
      for (const item of page.items) {
        seen.add(item.ref);
        list.append(row(item));
      }
      feedback.textContent = seen.size ? "" : t("没有匹配的可见资料。", "No matching visible context.");
      next = page.next_cursor ?? "";
      more.hidden = !next;
    } catch (error) {
      if (valid()) feedback.textContent = t("读取失败，请核对路径或重新打开资料。", "Check the path or reopen Context. ") + writeError(error).message;
    } finally {
      if (valid()) more.disabled = false;
    }
  }

  function row(item: SharedContextItem) {
    const box = element("article", "", "shared-row");
    const actions = element("div", "", "line");
    const label = element("strong");
    const source = element("details");
    source.append(element("summary", [kinds[item.kind], taskLabel(scope.tree_id, item.task_id, item.admission_seq), item.ref].join(" · ")),
      element("p", t("轮次 ID ", "Turn ID ") + item.run_id + "\n" + t("任务 ID ", "Task ID ") + item.task_id));
    box.append(label, source);
    if (item.state !== "excluded") {
      if (item.path) box.append(element("code", item.path));
      if (item.excerpt) box.append(element("p", item.excerpt, "shared-text"));
    }
    box.append(actions);
    const ref = item.ref;
    function showState() {
      const flags = [];
      if (item.state === "excluded") flags.push(t("已排除", "Excluded"));
      if (item.state === "known") flags.push(t("目标已知", "Known to target"));
      if (item.pinned) flags.push(t("已固定", "Pinned"));
      if (item.confirmed) flags.push(t("已确认", "Confirmed"));
      if (view) {
        if (exclude.has(ref)) flags.push(t("本次排除", "Skip"));
        else if (include.has(ref)) flags.push(t("手动选入", "Selected"));
        else if (view.plan.import?.refs.includes(ref)) flags.push(t("纳入压缩", "Included for compaction"));
        else if (view.plan.sent.includes(ref)) flags.push(t("将发送", "Will send"));
        else if (item.state === "eligible") flags.push(t("已省略 · 时间或预算", "Omitted · age or budget"));
      }
      label.textContent = flags.join(" · ") || t("可共享", "Available");
    }
    showState();
    if (view) {
      const buttons = [choiceButton(t("选入", "Include")), choiceButton(t("排除", "Exclude")), choiceButton(t("自动", "Auto"))];
      function sync() {
        const index = include.has(ref) ? 0 : exclude.has(ref) ? 1 : 2;
        buttons.forEach((b,i) => b.setAttribute("aria-pressed", String(i === index)));
        buttons[0].textContent = item.state === "excluded" || view!.plan.skipped.includes(ref) ? t("显式选回", "Re-include") : t("选入", "Include");
        buttons[2].disabled = view!.plan.skipped.includes(ref);
        showState();
      }
      buttons.forEach((b,i) => b.onclick = () => {
        if (!current() || b.disabled || b.getAttribute("aria-pressed") === "true") return;
        if (i !== 2 && !include.has(ref) && !exclude.has(ref) && include.size + exclude.size >= maxContextRefs) {
          feedback.textContent = t(`最多选排 ${maxContextRefs} 片。`, `Choose up to ${maxContextRefs} fragments.`);
          return;
        }
        include.delete(ref);
        exclude.delete(ref);
        if (i === 0) include.add(ref);
        if (i === 1) exclude.add(ref);
        sync();
        summary.textContent = t(`已选 ${include.size} · 排除 ${exclude.size}，请重新准备。`, `${include.size} selected · ${exclude.size} excluded. Prepare again.`);
        view.onChange({ ...view.context, include: [...include], exclude: [...exclude] });
      });
      sync();
      actions.append(...buttons);
    } else if (root.state !== "running" && !root.archived_at) {
      const ops: Op[] = item.state === "excluded" ? ["restore"] : [item.pinned ? "unpin" : "pin", "exclude", "correct", "withdraw"];
      if (!item.confirmed && item.state !== "excluded") ops.splice(2, 0, "confirm");
      for (let op of ops) {
        const button = choiceButton(edits[op][0], op === "withdraw" ? "danger-outline" : "quiet");
        const toggle = op === "pin" || op === "unpin";
        if (toggle) pinButtons.set(ref, pinned => {
          item.pinned = pinned;
          op = pinned ? "unpin" : "pin";
          button.textContent = edits[op][0];
          showState();
        });
        button.onclick = event => {
          if (event.detail > 1 || !current() || writing || pinning || !button.isConnected) return;
          if (writes.has(root.tree_id)) {
            feedback.textContent = t("上次操作仍在等待回执或核实，请先查看顶部通知。", "A previous change is pending or unverified. Check notifications first.");
            return;
          }
          currentEdit?.remove();
          if (toggle) return void submit(button);
          const edit = element("dialog", "", "shared-edit");
          edit.setAttribute("aria-label", edits[op][0]);
          currentEdit = edit;
          const text = element("textarea");
          text.autocomplete = "off";
          text.spellcheck = false;
          text.setAttribute("aria-label", edits.correct[0]);
          const cancel = choiceButton(t("取消", "Cancel"));
          const save = choiceButton(t("确认", "Confirm") + " · " + edits[op][0], op === "withdraw" ? "danger" : op === "correct" ? "warning" : "primary");
          cancel.autofocus = op !== "correct";
          cancel.onclick = () => { edit.close(); edit.remove(); button.focus({ preventScroll: true }); };
          edit.oncancel = event => { event.preventDefault(); cancel.click(); };
          edit.append(element("p", edits[op][1]), element("code", ref));
          if (op === "correct") edit.append(text);
          edit.append(cancel, save);
          box.append(edit);
          edit.showModal();
          save.onclick = event => {
            if (event.detail > 1 || !edit.open || currentEdit !== edit) return;
            edit.close();
            void submit(edit, text.value);
          };

          async function submit(origin: HTMLElement, value = "") {
            const base_head_seq = root.head_seq;
            const valid = () => current() && origin.isConnected && session.root?.head_seq === base_head_seq && !session.root.archived_at;
            if (!valid() || writing || writes.has(root.tree_id)) return;
            const params = { ...scope, base_head_seq, ref, op, ...(op === "correct" && { text: value }) };
            writing = true;
            pinning = toggle;
            request = undefined;
            section.inert = true;
            const notice = element("div", "", "interaction-receipt");
            const result = element("p", t("正在保存…", "Saving…"));
            feedback.textContent = result.textContent;
            notice.append(element("strong", edits[op][0] + " · " + ref), result);
            document.getElementById("interaction-receipts")!.append(notice);
            const record = { workspace, notice };
            writes.set(root.tree_id, record);
            let unresolved = false;
            try {
              await update_shared_context({ params, ack, current: valid });
              if (!current()) return;
              if (toggle) {
                // A pin changes every fragment of the source without changing its version.
                const source = ref.split(":")[0];
                for (const [key, update] of pinButtons) {
                  if (key.split(":")[0] === source) update(params.op === "pin");
                }
              } else clear();
              feedback.textContent = t("已保存，等待会话同步。", "Saved. Waiting for the conversation to sync.");
            } catch (error) {
              pinning = false;
              const { message, unknown } = writeError(error);
              unresolved = unknown;
              result.textContent = (unknown ? t("结果未知，先核对会话，勿重复提交。", "Result unknown. Check this chat before submitting again. ")
                : t("保存失败，请检查内容和树头。", "Could not save. Check the text and tree head. ")) + message;
              if (unknown) offerUnlock(session, root.tree_id, ack.instance_id, notice);
              if (valid()) {
                if (unknown) clear();
                feedback.textContent = unknown ? t("结果未知，请核对资料并在顶部回执中解锁。", "Result unknown. Check the context, then unlock in Receipts.") : result.textContent;
              }
            } finally {
              if (!unresolved && writes.get(root.tree_id) === record) {
                writes.delete(root.tree_id);
                notice.remove();
              }
              writing = false;
              section.inert = pinning;
              more.disabled = false;
              if (toggle && current() && session.root !== root) syncPin(session.root!);
            }
          }
        };
        if (op === "withdraw") {
          const extra = element("details");
          extra.append(element("summary", t("更多操作", "More actions")), button);
          actions.append(extra);
        } else actions.append(button);
      }
    }
    return box;
  }
  // The subscription can advance before or after the write receipt. A cursor
  // belongs to its original head, so reload a paged result on the new head.
  function syncPin(latest: RootView) {
    if (writing) return;
    const synced = pinning && BigInt(latest.head_seq) === BigInt(root.head_seq) + 1n;
    pinning = false;
    section.inert = false;
    root = latest;
    if (!synced || next) void read();
    else feedback.textContent = t("已保存。", "Saved.");
  }
  queueMicrotask(() => void read());
  return Object.assign(section, { pinning: () => pinning, syncPin });
}
