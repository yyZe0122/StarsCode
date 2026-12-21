import { checkpointCall, root_turns } from "./bridge";
import { iconButton } from "./star-icons";
import { hasInputHistory } from "./history";
import { t } from "./i18n";
import { rememberOperation, unconfirmedWrite } from "./operation-receipts";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, CheckpointPage, RewindScope } from "./types";
import { fileMenu, previewContent, visible } from "./workspace-diff";
import "./rewind.css";

const nativeWarning = t("非 Git 目录仅保护 Native Write/Edit。Shell 和外部驱动直接写盘不受保护。",
  "Outside Git, only Native Write/Edit are protected. Direct writes by shells and external drivers are not covered.");
const unavailable = t("无法读取此检查点。", "Checkpoint unavailable.");
const scopes = { code: t("代码", "Code"), conversation: t("对话", "Conversation"), both: t("代码与对话", "Code and conversation") };

function action(text: string, click: () => void, style = "quiet") {
  const node = element("button", text, style);
  node.type = "button";
  node.onclick = click;
  return node;
}

export function checkpointDiff(host: HTMLElement, load: (offset: number, entry_id?: string) => Promise<CheckpointPage>,
  current: () => boolean, initial?: CheckpointPage) {
  const list = element("div", "", "checkpoint-files");
  const preview = element("div", "", "diff-preview");
  const note = element("p");
  host.replaceChildren(note, list, preview);
  let request = 0;
  async function read(offset: number, entry_id?: string, first?: CheckpointPage, path?: string) {
    const id = ++request;
    preview.replaceChildren(element("p", t("正在读取…", "Loading…")));
    try {
      const page = first ?? await load(offset, entry_id);
      if (!current() || request !== id) return;
      preview.replaceChildren();
      if (page.preview) {
        const nav = element("div", "", "diff-nav");
        if (path === undefined || page.preview.entry_id !== entry_id) throw new Error();
        const body = previewContent(page.preview, nav, path, () => current() && request === id);
        preview.append(nav, body);
        return;
      }
      if (!offset) list.replaceChildren();
      note.textContent = page.kind === "native_fallback" ? nativeWarning : page.kind === "unavailable" ? unavailable : "";
      note.hidden = !note.textContent;
      if (!page.entries.length && page.kind !== "unavailable") list.append(element("p", t("没有文件改动。", "No files changed.")));
      for (const file of page.entries) {
        const stats = file.binary ? t("二进制", "Binary") : file.too_large ? t("过大", "Too large") : "+" + file.additions + " −" + file.deletions;
        const fileButton = action(file.status + "  " + visible(file.path) + "   " + stats, () => {
          list.querySelectorAll("[aria-pressed]").forEach(node => node.removeAttribute("aria-pressed"));
          fileButton.setAttribute("aria-pressed", "true");
          void read(offset, file.entry_id, undefined, file.path);
        });
        if (file.entry_id && !file.binary && !file.too_large) fileMenu(fileButton, file.path, current, fileButton);
        else {
          fileButton.setAttribute("aria-disabled", "true");
          fileButton.onclick = null;
          fileMenu(fileButton, file.path, current);
        }
        list.append(fileButton);
      }
      list.querySelector(".checkpoint-more")?.remove();
      if (page.next_offset) list.append(action(t("更多文件", "More files"), () => void read(page.next_offset), "checkpoint-more"));
    } catch {
      if (current() && request === id) preview.replaceChildren(element("p", unavailable));
    }
  }
  void read(0, undefined, initial);
}

let sync: (() => void) | undefined;
export function syncRewind() { sync?.(); }

export function rewindProblem(session: ThreadSession, diffOnly = false) {
  const { root } = session;
  if (!root || root.tree_id !== session.selectedTree || !session.subscribed || !session.caughtUp || session.deleteBlocked
    || session.worktreeCleaned || root.state === "running" || !diffOnly && (root.archived_at || root.pending.length || root.handoff_state === "unconfirmed")) {
    return t("请先打开空闲会话，完成待处理项并核实未确认的投递。归档会话须先恢复才能回滚。",
      "Open an idle conversation, resolve pending items and verify unconfirmed delivery. Restore archived conversations before rewinding.");
  }
  return session.allows(diffOnly ? "turn_diff" : "rewind_preview") ? "" : t("当前 Core 未提供此功能。", "This Core does not support this action.");
}

export function openRewind(session: ThreadSession, run?: string, diffOnly = false) {
  const { generation, workspace, root, connection } = session;
  const dialog = element("dialog", "", "session-dialog rewind-dialog");
  const title = element("h2", diffOnly ? t("本轮 Diff", "Turn diff") : t("回滚到所选轮次之前", "Rewind to before a turn"));
  const close = iconButton(action("", () => dialog.close()), "close", t("关闭", "Close"));
  const header = element("div", "", "rewind-header");
  header.append(title, close);
  const content = element("section");
  const status = element("p");
  status.setAttribute("role", "status");
  dialog.setAttribute("aria-label", title.textContent!);
  dialog.append(header, status, content);
  document.body.append(dialog);
  dialog.showModal();
  let writing = false;
  let done = false;
  function current() {
    return dialog.open && !done && session.generation === generation && session.connection === connection
      && session.subscribed && !session.deleteBlocked && session.root?.head_seq === head_seq && session.selectedTree === tree_id;
  }
  const { tree_id = "", head_seq = "" } = root ?? {};
  const invalidate = () => { if (!writing && !done && !current()) dialog.close(); };
  dialog.oncancel = event => { if (writing) event.preventDefault(); };
  dialog.onclose = () => { if (sync === invalidate) sync = undefined; dialog.remove(); };
  const problem = rewindProblem(session, diffOnly);
  if (problem || connection.status !== "connected" || !current()) {
    status.textContent = problem;
    return;
  }
  sync = invalidate;
  const ack = connection.negotiated;
  const base = { workspace, tree_id, head_seq };

  async function list(before_start_seq?: string) {
    status.textContent = t("正在读取轮次…", "Loading turns…");
    try {
      const page = await root_turns({ params: { ...base, ...(before_start_seq && { before_start_seq }), limit: 16,
        ...(hasInputHistory(connection) && { include_input: true }) } });
      if (!current()) return;
      status.textContent = page.turns.length ? t("选择起始轮次。之后的所有有效轮次也会受影响。", "Select a turn. All later active turns are included.")
        : t("没有可回滚的轮次。", "No turns to rewind.");
      content.querySelector(".checkpoint-more")?.remove();
      for (const turn of page.turns.reverse()) {
        const text = turn.input?.text?.trim().slice(0, 100) || turn.run_id;
        const item = action("#" + turn.start_seq + " · " + new Date(turn.started_at).toLocaleString() + "\n" + visible(text),
          () => void select(turn.run_id), "quiet rewind-turn");
        item.disabled = !turn.end_seq;
        content.append(item);
      }
      if (page.has_more) content.append(action(t("更早的轮次", "Earlier turns"), () => void list(page.next_before_start_seq), "checkpoint-more"));
    } catch {
      if (current()) status.textContent = t("读取轮次失败，请重新打开。", "Could not read turns. Reopen the dialog.");
    }
  }

  async function select(run_id: string) {
    if (!current()) return;
    const target = { ...base, run_id };
    status.textContent = t("所选轮次 · ", "Selected turn · ") + run_id;
    content.replaceChildren();
    if (session.supports("core")) {
      const diff = element("section");
      content.append(element("h3", t("本轮文件改动", "File changes in this turn")), diff);
      checkpointDiff(diff, async (offset, entry_id) => (await checkpointCall("turn_diff", {
        ack, current, params: { ...target, offset, entry_id },
      })).diff, current);
    }
    if (diffOnly) return;
    const summary = element("p", t("正在核对回滚范围…", "Checking the rewind scope…"));
    content.append(summary);
    try {
      const plan = await checkpointCall("rewind_preview", { ack, current, params: target });
      if (!current()) return;
      summary.textContent = t("共 " + plan.turn_count + " 轮。对话回退会保留原始审计记录。",
        plan.turn_count + " turn(s). Rewinding conversation keeps the original audit log.");
      if (plan.native_only) content.append(element("p", nativeWarning));
      if (plan.status === "conflict") content.append(element("p", t("以下路径有冲突，仅可回退对话。", "Conflicting paths. Only conversation rewind is available.")));
      else if (plan.status !== "ready") content.append(element("p", t("代码检查点不可用，仅可回退对话。", "Code checkpoint unavailable. Only conversation rewind is available.")));
      else content.append(element("p", t("将还原的路径数 · ", "Paths to restore · ") + plan.path_count));
      if (plan.paths.length) content.append(element("pre", plan.paths.map(path => visible(path)).join("\n")
        + (plan.path_count > plan.paths.length ? "\n…" : ""), "rewind-paths"));
      const choices = element("fieldset", "", "rewind-choices");
      choices.append(element("legend", t("回滚范围", "Rewind scope")));
      const confirm = action(t("确认回滚", "Confirm rewind"), () => void apply(), "danger-outline");
      confirm.disabled = true;
      let scope: RewindScope | undefined;
      for (const value of Object.keys(scopes) as RewindScope[]) {
        const radio = element("input");
        radio.type = "radio";
        radio.name = "scope";
        radio.disabled = value !== "conversation" && plan.status !== "ready";
        radio.onchange = () => {
          scope = value;
          confirm.disabled = false;
          confirm.textContent = t("确认回滚", "Confirm rewind") + " · " + scopes[value];
        };
        const label = element("label");
        label.append(radio, scopes[value]);
        choices.append(label);
      }
      content.append(choices, confirm);
      async function apply() {
        if (!scope || !current() || writing) return;
        const original = { method: "rewind_apply" as const, tree_id, run_id, head_seq, scope };
        const location = [t("回滚", "Rewind"), scopes[scope], workspace, tree_id, run_id].join(" · ");
        writing = choices.disabled = confirm.disabled = close.disabled = true;
        status.textContent = t("正在回滚…", "Rewinding…");
        try {
          const result = await checkpointCall("rewind_apply", { ack, current, params: { ...target, token: plan.token, scope } });
          status.textContent = result.status === "applied" ? t("已回滚", "Rewound") + " · " + scopes[result.scope]
            : result.status === "code_partial" ? t("仅还原部分路径，对话未更改。已还原路径数 · ",
              "Some paths were restored. Conversation unchanged. Restored paths · ") + result.applied
            : result.status === "code_applied_only" ? t("代码已还原，审计写入失败，对话未更改。", "Code restored. Audit write failed. Conversation unchanged.")
            : t("代码已还原，请核实审计记录和对话状态，勿重复提交。", "Code restored. Verify the log and conversation. Do not resubmit.");
          if (result.status === "code_applied_log_unknown") rememberOperation(location, status.textContent);
        } catch (error) {
          status.textContent = t("回滚未确认，请核对文件与对话状态，勿重复提交。", "Rewind unconfirmed. Verify files and conversation before taking further action.");
          if (unconfirmedWrite(error)) rememberOperation(location, status.textContent, (error as BridgeError)?.request_id,
            { session, origin_instance: ack.instance_id, target: original });
        } finally {
          const reload = current();
          writing = close.disabled = false;
          done = true;
          content.replaceChildren();
          if (reload) { session.refreshRoots(); void session.openTree(tree_id); }
        }
      }
    } catch {
      if (current()) summary.textContent = t("无法预览回滚。请核实会话状态后重新打开。", "Cannot preview rewind. Check the conversation and reopen.");
    }
  }
  if (run) void select(run);
  else void list();
}
