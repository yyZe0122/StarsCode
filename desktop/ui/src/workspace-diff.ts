import { t } from "./i18n";
import { iconButton, iconReason, starIcon } from "./star-icons";
import { bindContextMenu, controlItem, copyItem, copyPath } from "./context-menu";
import { root_worktree_diff, workspace_diff } from "./bridge";
import { worktreeError } from "./workspace-picker";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, DiffEntry, DiffPreview, RootWorktreeDiffPage, WorkspaceDiffPage } from "./types";
import "./workspace-diff.css";

type Group = "staged" | "unstaged" | "baseline";
type Page = WorkspaceDiffPage | RootWorktreeDiffPage;
function filesIn(page: Page, group: Group) {
  return "entries" in page ? page.entries : group === "baseline" ? [] : page[group];
}
type Choice = { group: Group; path: string; id: string };
type Position = Pick<Choice, "group" | "path"> & { top: number; left: number };
const statusNames = { A: t("新增", "Added"), M: t("修改", "Modified"), D: t("删除", "Deleted"), T: t("类型变化", "Type changed"), U: t("冲突", "Conflict") };
const errors = new Map([
  ["not_git_root", t("请选择 Git 工作树根目录。普通文件夹、裸仓库和仓库子目录无法查看改动。",
    "Select the root of a Git worktree. Ordinary folders, bare repositories and repository subfolders are unsupported.")],
  ["invalid_workspace", t("项目路径无效或不可用，请重新打开本机项目目录。", "Invalid or inaccessible project path. Reopen the local project folder.")],
  ["unsafe_repository", t("仓库配置或路径未通过安全检查，已停止读取。", "Repository settings or paths failed safety checks. Reading stopped.")],
  ["git_unavailable", t("未找到可用的本机 Git，请检查安装和 PATH。", "Local Git unavailable. Check the installation and PATH.")],
  ["git_failed", t("Git 读取失败，请检查仓库状态后刷新。", "Could not read Git changes. Check repository status and refresh.")],
  ["diff_stale", t("文件改动已变化，请刷新列表后重新选择。", "File changes are out of date. Refresh the list and select again.")],
  ["deadline_exceeded", t("读取 Git 改动超时，请稍后刷新。", "Reading Git changes timed out. Refresh later.")],
  ["unsupported_command", t("当前连接不支持查看项目改动。", "This connection cannot view project changes.")],
  ["instance_changed", t("Core 实例已更换，请重新打开项目改动。", "Core instance changed. Reopen Project changes.")],
  ["core_closing", t("Core 正在关闭，请重新连接后再试。", "Core is shutting down. Reconnect and try again.")],
  ["invalid_result", t("改动结果与请求不符，请刷新列表。", "Changes do not match the request. Refresh the list.")],
  ["protocol_error", t("项目改动的请求或结果格式无效。", "Invalid project changes request or result format.")],
  ["receipt_too_large", t("改动结果超出传输上限。", "Changes exceed the transfer limit.")],
]);

// Keep tabs and line breaks in code, but make them explicit in file names.
export function visible(text: string, code = false) {
  return text.replace(/[\p{Cc}\p{Cf}\u2028\u2029]/gu, ch => {
    if (ch === "\n") return code ? ch : "\\n";
    if (ch === "\t") return code ? ch : "\\t";
    if (ch === "\r") return "\\r";
    return "\\u{" + ch.codePointAt(0)!.toString(16).toUpperCase() + "}";
  });
}

export function fileMenu(row: HTMLElement, path: string, current: () => boolean, open?: HTMLButtonElement) {
  if (!open) row.tabIndex = 0;
  bindContextMenu(row, () => {
    const items = [copyPath(path)];
    if (open) items.unshift(controlItem(open, t("查看差异", "View diff")));
    return { current, items };
  });
}

type Quote = (location: string, line: string) => void;

export function previewContent(preview: DiffPreview, navigation: HTMLElement, path: string, current: () => boolean, quote?: Quote) {
  if (preview.kind !== "text") {
    const message = element("p", {
      binary: t("二进制或非 UTF-8 内容，无法预览。", "Binary or non-UTF-8 content. Preview unavailable."),
      too_large: t("文件超过 8 MiB 或差异超过 64 KiB，无法预览。", "File over 8 MiB or diff over 64 KiB. Preview unavailable."),
      metadata: t("仅有元数据变化，没有文本差异块。", "Metadata changes only. No text diff."),
    }[preview.kind]);
    fileMenu(message, path, current);
    return message;
  }
  const patch = element("pre");
  patch.tabIndex = 0;
  const text = visible(preview.text, true);
  bindContextMenu(patch, () => ({ current, items: [copyItem(t("复制可见补丁", "Copy visible patch"), text), copyPath(path)] }));
  patch.setAttribute("aria-label", t("旧行号、新行号与差异，加号表示新增，减号表示删除",
    "Old line, new line and diff. Plus indicates additions and minus indicates deletions."));
  // Core supplies one file's unified hunks, starting at the first @@.
  // Respect each new range. A no-newline marker consumes neither side.
  let oldLine = 0;
  let newLine = 0;
  let added = 0;
  let removed = 0;
  let digits = 1;
  const hunks: HTMLElement[] = [];
  const buttons: HTMLButtonElement[] = [];
  let active = 0;
  const body = element("span", "", "diff-lines");
  for (const line of text.replace(/\n$/, "").split("\n")) {
    const range = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(line);
    if (range) {
      oldLine = Number(range[1]);
      newLine = Number(range[2]);
    }
    const add = line.startsWith("+");
    const remove = line.startsWith("-");
    const context = line.startsWith(" ");
    if (add) added++;
    if (remove) removed++;
    const row = element("span", "", add ? "diff-add" : remove ? "diff-remove" : range ? "diff-hunk" : "");
    if (range) hunks.push(row);
    digits = Math.max(digits, String(oldLine).length, String(newLine).length);
    const old = context || remove ? String(oldLine++) : "";
    const next = context || add ? String(newLine++) : "";
    let gutter: HTMLElement;
    if (quote && hunks.length && (old || next)) {
      const location = [old && t("旧 ", "Old ") + old, next && t("新 ", "New ") + next].filter(Boolean).join(" · ");
      const button = element("button", "", "quiet diff-gutter");
      const index = buttons.length;
      button.type = "button";
      button.title = t("引用到输入框", "Quote in draft") + " · " + location;
      button.setAttribute("aria-label", button.title);
      button.tabIndex = index ? -1 : 0;
      button.onfocus = () => {
        buttons[active].tabIndex = -1;
        active = index;
        button.tabIndex = 0;
      };
      button.onkeydown = event => {
        const to = event.key === "ArrowUp" ? index - 1 : event.key === "ArrowDown" ? index + 1
          : event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 : undefined;
        if (to === undefined || event.altKey || event.ctrlKey || event.metaKey) return;
        event.preventDefault();
        buttons[to]?.focus();
      };
      button.onclick = event => {
        if (event.detail <= 1 && current() && button.isConnected) quote(location, line);
      };
      buttons.push(button);
      gutter = button;
    } else gutter = element("span", "", "diff-gutter");
    gutter.append(element("span", range ? t("旧", "Old") : old), element("span", range ? t("新", "New") : next));
    row.append(gutter, element("bdi", line));
    body.append(row);
  }
  patch.append(body);
  if (buttons.length) {
    patch.classList.add("can-quote");
    const tip = t("点击行号引用到输入框，↑ ↓ 选行，Enter 引用。", "Click a line number to quote in your draft. ↑ ↓ Select line, Enter Quote.");
    patch.setAttribute("aria-description", tip);
    navigation.append(element("span", t("点行号引用", "Click line # to quote"), "diff-quote-tip"));
    navigation.title = tip;
  }
  patch.style.setProperty("--line-number", Math.max(digits, t("旧", "Old").length) + 1 + "ch");
  const stats = element("span", "", "diff-stats");
  stats.append(element("span", "+" + added, "diff-add"), element("span", "−" + removed, "diff-remove"));
  navigation.prepend(stats);
  if (hunks.length) {
    const prev = iconButton(element("button", "", "quiet"), "up", t("上一处差异", "Previous change"));
    const next = iconButton(element("button", "", "quiet"), "down", t("下一处差异", "Next change"));
    const position = element("span");
    let index = 0;
    function mark(at: number) {
      hunks[index].removeAttribute("aria-current");
      hunks[index].classList.remove("diff-located");
      index = at;
      hunks[index].setAttribute("aria-current", "true");
      position.textContent = `${index + 1} / ${hunks.length}`;
      prev.disabled = index === 0;
      next.disabled = index === hunks.length - 1;
      iconReason(prev, prev.disabled ? t("已到首处", "First change") : "");
      iconReason(next, next.disabled ? t("已到末处", "Last change") : "");
    }
    function jump(at: number) {
      mark(at);
      hunks[at].classList.add("diff-located");
      patch.scrollTop = hunks[at].offsetTop;
    }
    prev.onclick = () => jump(index - 1);
    next.onclick = () => jump(index + 1);
    patch.onscroll = () => {
      const top = patch.scrollTop + 1;
      // Near the bottom several hunks may share the same scroll offset.
      if (top >= patch.scrollHeight - patch.clientHeight && hunks[index].offsetTop >= top - 1) return;
      let at = index;
      while (at > 0 && hunks[at].offsetTop > top) at--;
      while (at + 1 < hunks.length && hunks[at + 1].offsetTop <= top) at++;
      if (at !== index) mark(at);
    };
    navigation.append(prev, position, next);
    mark(0);
  }
  return patch;
}

export function createWorkspaceDiff(session: ThreadSession, insertQuote: (text: string) => string) {
  const view = document.getElementById("diff-view")!;
  const refresh = iconButton(document.querySelector("#diff-refresh")!, "refresh", t("刷新项目改动", "Refresh project changes"));
  const status = document.getElementById("diff-status")!;
  const explanation = view.querySelector("p")!;
  const ordinary = explanation.textContent;
  const list = document.getElementById("diff-list")!;
  const selection = document.getElementById("chat-diff-selection")!;
  const preview = element("div", "", "diff-preview");
  preview.hidden = true;
  view.append(preview);
  let ownsView: (() => boolean) | undefined;
  let request = 0;
  const positions = new Map<string, { file?: Position; listTop: number; folded: Set<string> }>();
  let folded = new Set<string>();
  let repository = "";
  let listTop = 0;
  let position: Position | undefined;

  let baseline: { worktree_id: string; base_oid: string; offsets: number[] } | undefined;

  function available(useBaseline = false) {
    const { connection, workspace } = session;
    return !!workspace && connection.status === "connected" && !session.worktreeCleaned
      && (useBaseline ? session.allows("root_worktree_diff") && session.workspaceProject?.worktree_state === "active"
        : session.allows("workspace_diff"));
  }

  function current(target = repository) {
    return target === repository && !view.hidden && available(!!baseline) && !!ownsView?.()
      && (!baseline || session.workspaceProject?.worktree_id === baseline.worktree_id && session.workspaceProject.base_oid === baseline.base_oid);
  }

  function remember() {
    if (!list.hidden && list.childElementCount) {
      listTop = list.scrollTop;
      folded = new Set(Array.from(list.querySelectorAll<HTMLDetailsElement>("details"))
        .filter(section => !section.open).map(section => section.dataset.group!));
    }
    const patch = preview.querySelector("pre");
    if (position && patch) {
      position.top = patch.scrollTop;
      position.left = patch.scrollLeft;
    }
  }

  function forget() {
    positions.clear();
    folded.clear();
    listTop = 0;
    position = undefined;
  }

  function resetPreview() {
    preview.hidden = true;
    preview.replaceChildren();
    selection.replaceChildren();
    list.hidden = false;
  }

  function clear() {
    if (!ownsView) return;
    if (current() && !baseline) {
      remember();
      positions.set(repository, { listTop, folded, ...(position && { file: position }) });
    } else if (!current()) forget();
    baseline = undefined;
    explanation.textContent = ordinary;
    ownsView = undefined;
    request++;
    refresh.setAttribute("aria-busy", "false");
    status.textContent = "";
    resetPreview();
    list.replaceChildren();
  }

  function open(target: string, useBaseline = false) {
    const { connection, generation, workspace, selectedTree } = session;
    if (connection.status !== "connected" || !available(useBaseline)) return;
    if (useBaseline) {
      const { worktree_id, base_oid, base_ref } = session.workspaceProject!;
      if (!worktree_id || !base_oid || target !== workspace) return;
      baseline = { worktree_id, base_oid, offsets: [0] };
      explanation.textContent = [base_ref?.replace(/^refs\/heads\//, ""), base_oid.slice(0, 12),
        t("固定基线 → 当前磁盘，含已提交和未提交改动", "Fixed baseline → disk, including committed and uncommitted changes")].join(" · ");
      explanation.title = base_oid;
    } else explanation.removeAttribute("title");
    const instance = connection.negotiated.instance_id;
    repository = target;
    const saved = baseline ? undefined : positions.get(target);
    folded = saved?.folded ?? new Set();
    position = saved?.file;
    listTop = saved?.listTop ?? 0;
    ownsView = () => repository === target && session.connection === connection && connection.negotiated.instance_id === instance
      && session.generation === generation && session.workspace === workspace && session.selectedTree === selectedTree;
    void read();
  }

  function select(choice: Choice) {
    if (!current()) return;
    remember();
    position = { group: choice.group, path: choice.path, top: 0, left: 0 };
    void read(choice);
  }

  function tracked(group: Group, entry: DiffEntry, title: string) {
    const repo = repository, ticket = request;
    const valid = () => current(repo) && ticket === request;
    const row = element("li");
    const label = element("span", statusNames[entry.status], "diff-label");
    label.dataset.status = entry.status;
    const name = element("bdi", visible(entry.path));
    const id = entry.entry_id;
    if (!id) {
      const item = element("div", "", "diff-file");
      item.append(label, name, element("span", t("仅状态", "Status only"), "diff-only"));
      row.append(item);
      fileMenu(item, entry.path, valid);
      return row;
    }
    const button = element("button", "", "quiet diff-file");
    button.dataset.entry = id;
    button.dataset.group = title;
    button.append(label, name);
    button.setAttribute("aria-label", [title, label.textContent, name.textContent].join(" · "));
    button.onclick = () => { if (valid() && list.contains(button)) select({ group, path: entry.path, id }); };
    fileMenu(row, entry.path, valid, button);
    row.append(button);
    return row;
  }

  function groupMenu(heading: HTMLElement, files: HTMLElement, paths: string[]) {
    if (!paths.length) return;
    const repo = repository, ticket = request;
    heading.tabIndex = 0;
    bindContextMenu(heading, () => {
      const first = files.querySelector<HTMLButtonElement>("button[data-entry]");
      const items = [copyItem(t("复制本组路径", "Copy paths in group"), paths.map(path => visible(path)).join("\n"))];
      if (first) items.unshift(controlItem(first, t("查看本组首个差异", "View first diff in group")));
      return { current: () => current(repo) && ticket === request, items };
    });
  }

  function fileGroup(group: string, heading: HTMLElement, files: HTMLElement, paths: string[]) {
    if (!paths.length) return heading;
    const section = element("details");
    section.dataset.group = group;
    section.open = !folded.has(group);
    const summary = element("summary");
    summary.append(heading);
    groupMenu(summary, files, paths);
    section.append(summary, files);
    return section;
  }

  function previewFile(file: DiffPreview) {
    // The fresh list determines both neighbours. Even identical paths in
    // different groups have separate opaque entry IDs.
    const buttons = Array.from(list.querySelectorAll<HTMLButtonElement>("button[data-entry]"));
    const index = buttons.findIndex(item => item.dataset.entry === file.entry_id);
    const selected = buttons[index];
    const navigation = element("div", "", "diff-nav");
    const step = (symbol: "previous" | "next", label: string, target: HTMLButtonElement | undefined) => {
      const button = iconButton(element("button", "", "quiet"), symbol, label);
      button.type = "button";
      button.disabled = !target;
      if (!target) iconReason(button, symbol === "previous" ? t("已到首个文件", "First file") : t("已到最后一个文件", "Last file"));
      if (target) button.onclick = () => target.click();
      return button;
    };
    const choose = element("button", "", "quiet diff-switch");
    const name = element("bdi", selected.dataset.group + " · " + selected.querySelector("bdi")!.textContent);
    choose.title = t("切换文件", "Switch file") + " · " + name.textContent;
    choose.setAttribute("aria-label", choose.title);
    choose.append(name, starIcon("chevron"));
    choose.onclick = () => {
      position = undefined;
      const section = selected.closest("details");
      if (section) section.open = true;
      resetPreview();
      list.scrollTop = listTop;
      selected.focus({ preventScroll: true });
      selected.scrollIntoView({ block: "nearest" });
    };
    selection.append(choose, step("previous", t("上个文件", "Previous file"), buttons[index - 1]),
      step("next", t("下个文件", "Next file"), buttons[index + 1]));
    const repo = repository, ticket = request, target = position!;
    const valid = () => current(repo) && request === ticket && position === target;
    fileMenu(choose, target.path, valid);
    const feedback = element("div", "", "diff-quote-feedback");
    feedback.setAttribute("role", "status");
    const quote: Quote = (location, line) => {
      const base = session.workspace.replace(/[\\/]+$/, "") + (session.workspace.includes("\\") ? "\\" : "/");
      const relative = repo === session.workspace ? "." : repo.startsWith(base) ? repo.slice(base.length) : "";
      if (!relative || /[\\/]/.test(relative) || relative === ".." || target.group === "baseline") return;
      const group = target.group === "staged" ? t("已暂存", "Staged") : t("未暂存", "Unstaged");
      const source = ["Git", t("仓库 ", "Repository ") + visible(relative), group, visible(target.path), location];
      const problem = insertQuote(source.join(" · ") + "\n> " + line);
      feedback.classList.toggle("diff-error", !!problem);
      feedback.textContent = problem || t("已引用到普通草稿", "Quoted in message draft") + " · " + location;
    };
    const content = previewContent(file, navigation, target.path, valid, baseline ? undefined : quote);
    preview.replaceChildren(navigation, content, feedback);
    list.hidden = true;
    preview.hidden = false;
    if (position) {
      content.scrollTop = position.top;
      content.scrollLeft = position.left;
    }
  }

  function displayBaseline(page: RootWorktreeDiffPage) {
    const { offsets } = baseline!;
    const label = t("基线 Diff", "Baseline diff");
    const heading = element("h3", label + " · " + page.entries.length);
    const controls = element("span");
    const back = element("button", t("上一页", "Previous"), "quiet");
    const next = element("button", t("下一页", "Next"), "quiet");
    back.disabled = offsets.length === 1;
    next.disabled = !page.next_offset;
    function navigate(forward: boolean) {
      if (forward) offsets.push(page.next_offset);
      else offsets.pop();
      listTop = 0;
      position = undefined;
      void read();
    }
    back.onclick = () => navigate(false);
    next.onclick = () => navigate(true);
    if (!back.disabled || !next.disabled) controls.append(back, String(offsets.length), next);
    heading.append(controls);
    const files = element("ul");
    for (const entry of page.entries) files.append(tracked("baseline", entry, label));
    groupMenu(heading, files, page.entries.map(file => file.path));
    status.textContent = page.entries.length ? "" : t("磁盘内容与基线一致。", "No changes from the baseline.");
    list.replaceChildren(heading, files);
    if (page.preview) previewFile(page.preview);
    else list.scrollTop = listTop;
  }

  function display(page: WorkspaceDiffPage) {
    const count = page.staged.length + page.unstaged.length + page.untracked.length;
    status.className = page.truncated ? "diff-limit" : "";
    status.textContent = page.truncated ? t("列表已截断，仅显示部分改动。", "List truncated. Only some changes are shown.")
      : !count ? t("当前工作树没有改动。", "No changes in this worktree.") : "";
    const contents = document.createDocumentFragment();
    if (count) {
      for (const group of ["staged", "unstaged"] as const) {
        const items = page[group];
        const title = group === "staged" ? t("已暂存", "Staged") : t("未暂存", "Unstaged");
        const scope = group === "staged" ? t("HEAD → 暂存区", "HEAD → Index") : t("暂存区 → 工作区", "Index → Worktree");
        const heading = element("h3", title + " · " + items.length);
        heading.append(element("span", scope));
        const files = element("ul");
        for (const entry of items) files.append(tracked(group, entry, title));
        contents.append(fileGroup(group, heading, files, items.map(file => file.path)));
      }
      const files = element("ul");
      const repo = repository, ticket = request;
      for (const path of page.untracked) {
        const item = element("li", visible(path), "diff-file");
        fileMenu(item, path, () => current(repo) && ticket === request);
        files.append(item);
      }
      const heading = element("h3", t("未跟踪 · ", "Untracked · ") + page.untracked.length);
      contents.append(fileGroup("untracked", heading, files, page.untracked));
    }
    list.replaceChildren(contents);
    if (page.preview) previewFile(page.preview);
    else list.scrollTop = listTop;
  }

  async function read(choice?: Choice) {
    const { connection } = session;
    const workspace = repository;
    if (!current() || connection.status !== "connected") return;
    const ticket = ++request;
    const valid = () => ticket === request && current(workspace);
    refresh.setAttribute("aria-busy", "true");
    if (list.contains(document.activeElement) || selection.contains(document.activeElement)) view.focus({ preventScroll: true });
    resetPreview();
    list.replaceChildren();
    status.className = "";
    if (!choice) {
      status.textContent = t("正在读取项目改动…", "Loading project changes…");
    } else {
      status.textContent = t("正在读取差异…", "Loading diff…");
    }
    try {
      const guard = { ack: connection.negotiated, current: valid };
      const entry = choice ? { entry_id: choice.id } : {};
      let page: Page;
      if (baseline) {
        const { worktree_id, offsets, base_oid } = baseline;
        page = await root_worktree_diff({ ...guard, params: { worktree_id, offset: offsets.at(-1)!, ...entry } });
        if (page.base_oid !== base_oid) throw { code: "invalid_result" };
      } else {
        page = await workspace_diff({ ...guard, params: { workspace, ...entry } });
      }
      if (!valid()) return;
      if (page.preview?.entry_id !== choice?.id || choice && !filesIn(page, choice.group).some(item =>
        item.entry_id === choice.id && item.path === choice.path)) {
        throw { code: "invalid_result" } satisfies BridgeError;
      }
      if (!choice && position) {
        // Never reuse an entry ID from an old list or cross staging groups.
        const { group, path } = position;
        const id = filesIn(page, group).find(item => item.path === path)?.entry_id;
        if (id) return void read({ group, path, id });
        position = undefined;
      }
      if ("entries" in page) displayBaseline(page);
      else display(page);
      if (choice && document.activeElement === view) selection.querySelector("button")!.focus({ preventScroll: true });
    } catch (error) {
      if (!valid()) return;
      if (list.contains(document.activeElement)) refresh.focus();
      resetPreview();
      position = undefined;
      list.replaceChildren();
      status.className = "diff-error";
      const code = (error as BridgeError | null)?.code ?? "";
      if (code === "worktree_cleaned") return session.markWorktreeCleaned();
      status.textContent = code.startsWith("worktree_") ? worktreeError(error) : errors.get(code) ?? t("无法读取项目改动，请稍后刷新。", "Could not load project changes. Refresh later.");
    } finally {
      if (valid()) refresh.setAttribute("aria-busy", "false");
    }
  }

  refresh.onclick = () => {
    remember();
    if (baseline) {
      baseline.offsets = [0];
      listTop = 0;
      position = undefined;
    }
    void read();
  };
  return { available, current, open, clear, forget };
}
