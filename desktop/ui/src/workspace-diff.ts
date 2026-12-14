import { workspace_diff } from "./bridge";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { BridgeError, DiffEntry, DiffPreview, WorkspaceDiffPage } from "./types";
import "./workspace-diff.css";

type Group = "staged" | "unstaged";
type Choice = { group: Group; path: string; id: string };
const statusNames = { A: "新增", M: "修改", D: "删除", T: "类型变化", U: "冲突" };
const errors = new Map([
  ["not_git_root", "请选择 Git 工作树根目录。普通文件夹、裸仓库和仓库子目录无法查看改动。"],
  ["invalid_workspace", "项目路径无效或不可用，请重新打开本机项目目录。"],
  ["unsafe_repository", "仓库配置或路径未通过安全检查，已停止读取。"],
  ["git_unavailable", "未找到可用的本机 Git，请检查安装和 PATH。"],
  ["git_failed", "Git 读取失败，请检查仓库状态后刷新。"],
  ["diff_stale", "文件改动已变化，请刷新列表后重新选择。"],
  ["deadline_exceeded", "读取 Git 改动超时，请稍后刷新。"],
  ["unsupported_command", "当前连接不支持查看项目改动。"],
  ["instance_changed", "Core 实例已更换，请重新打开项目改动。"],
  ["core_closing", "Core 正在关闭，请重新连接后再试。"],
  ["invalid_result", "改动结果与请求不符，请刷新列表。"],
  ["protocol_error", "项目改动的请求或结果格式无效。"],
  ["receipt_too_large", "改动结果超出传输上限。"],
]);

// Keep tabs and line breaks in code, but make them explicit in file names.
function visible(text: string, code = false) {
  return text.replace(/[\p{Cc}\p{Cf}\u2028\u2029]/gu, ch => {
    if (ch === "\n") return code ? ch : "\\n";
    if (ch === "\t") return code ? ch : "\\t";
    if (ch === "\r") return "\\r";
    return "\\u{" + ch.codePointAt(0)!.toString(16).toUpperCase() + "}";
  });
}

function previewContent(preview: DiffPreview) {
  if (preview.kind !== "text") {
    return element("p", {
      binary: "二进制或非 UTF-8 内容，无法预览。",
      too_large: "文件超过 1 MiB 或差异超过 64 KiB，无法预览。",
      metadata: "仅有元数据变化，没有文本差异块。",
    }[preview.kind]);
  }
  const patch = element("pre");
  patch.tabIndex = 0;
  patch.setAttribute("aria-label", "文本差异，加号表示新增，减号表示删除");
  const lines = visible(preview.text, true).split("\n");
  for (const [index, line] of lines.entries()) {
    const style = line.startsWith("+") ? "diff-add" : line.startsWith("-") ? "diff-remove"
      : line.startsWith("@@ ") ? "diff-hunk" : "";
    const text = line + (index + 1 < lines.length ? "\n" : "");
    patch.append(style ? element("span", text, style) : text);
  }
  return patch;
}

export function createWorkspaceDiff(session: ThreadSession) {
  const view = document.getElementById("diff-view")!;
  const refresh = document.getElementById("diff-refresh")!;
  const status = document.getElementById("diff-status")!;
  const list = document.getElementById("diff-list")!;
  let ownsView: (() => boolean) | undefined;
  let request = 0;

  function available() {
    const { connection, workspace } = session;
    return !!workspace && connection.status === "connected" && connection.negotiated.major === 1
      && connection.negotiated.minor === 7 && connection.negotiated.capabilities.includes("workspace_diff");
  }

  function current() {
    return !view.hidden && available() && !!ownsView?.();
  }

  function clear() {
    if (!ownsView) return;
    ownsView = undefined;
    request++;
    status.textContent = "";
    list.replaceChildren();
  }

  function open() {
    const { connection, generation, workspace } = session;
    if (connection.status !== "connected" || !available()) return;
    const instance = connection.negotiated.instance_id;
    ownsView = () => session.connection === connection && connection.negotiated.instance_id === instance
      && session.generation === generation && session.workspace === workspace;
    view.scrollTop = 0;
    void read();
  }

  function toggle(button: HTMLButtonElement, choice: Choice) {
    const expanded = list.querySelector("button[aria-expanded=true]");
    expanded?.setAttribute("aria-expanded", "false");
    list.querySelector(".diff-preview")?.remove();
    if (expanded === button) {
      request++;
      return;
    }
    const loading = element("p", "正在读取差异…", "diff-preview");
    loading.setAttribute("role", "status");
    button.setAttribute("aria-expanded", "true");
    button.after(loading);
    void read(choice);
  }

  function tracked(group: Group, entry: DiffEntry, preview?: DiffPreview) {
    const row = element("li");
    const label = element("span", statusNames[entry.status], "diff-label");
    const name = element("bdi", visible(entry.path));
    const id = entry.entry_id;
    if (!id) {
      const item = element("div", "", "diff-file");
      item.append(label, name, element("span", "仅状态", "diff-only"));
      row.append(item);
      return row;
    }
    const button = element("button", "", "quiet diff-file");
    button.dataset.entry = id;
    button.append(label, name);
    button.setAttribute("aria-expanded", String(preview?.entry_id === id));
    button.onclick = () => toggle(button, { group, path: entry.path, id });
    row.append(button);
    if (preview?.entry_id === id) {
      const content = previewContent(preview);
      content.classList.add("diff-preview");
      row.append(content);
    }
    return row;
  }

  function display(page: WorkspaceDiffPage) {
    const count = page.staged.length + page.unstaged.length + page.untracked.length;
    status.className = page.truncated ? "diff-limit" : "";
    status.textContent = page.truncated ? "列表已截断，仅显示部分改动。"
      : !count ? "当前工作树没有改动。" : "";
    const contents = document.createDocumentFragment();
    if (count) {
      for (const group of ["staged", "unstaged"] as const) {
        const items = page[group];
        const title = group === "staged" ? "已暂存" : "未暂存";
        const scope = group === "staged" ? "HEAD → 暂存区" : "暂存区 → 工作区";
        const heading = element("h3", title + " · " + items.length);
        heading.append(element("span", scope));
        const files = element("ul");
        for (const entry of items) files.append(tracked(group, entry, page.preview));
        contents.append(heading, files);
      }
      const files = element("ul");
      for (const path of page.untracked) files.append(element("li", visible(path), "diff-file"));
      contents.append(element("h3", "未跟踪 · " + page.untracked.length), files);
    }
    // A preview comes with a fresh list. Restore only focus still inside the old list.
    const focused = list.querySelector<HTMLButtonElement>("button:focus")?.dataset.entry;
    list.replaceChildren(contents);
    if (focused) {
      const next = Array.from(list.querySelectorAll("button")).find(button => button.dataset.entry === focused);
      (next ?? refresh).focus();
      if (next && page.preview?.entry_id === focused) next.nextElementSibling!.scrollIntoView({ block: "nearest" });
    }
  }

  async function read(choice?: Choice) {
    const { connection, workspace } = session;
    if (!current() || connection.status !== "connected") return;
    const ticket = ++request;
    const valid = () => ticket === request && current();
    if (!choice) {
      list.replaceChildren();
      status.className = "";
      status.textContent = "正在读取项目改动…";
    }
    try {
      const params = choice ? { workspace, entry_id: choice.id } : { workspace };
      const page = await workspace_diff({ params, ack: connection.negotiated, current: valid });
      if (!valid()) return;
      if (choice && !page[choice.group].some(item => item.entry_id === choice.id && item.path === choice.path)) {
        throw { code: "invalid_result" } satisfies BridgeError;
      }
      display(page);
    } catch (error) {
      if (!valid()) return;
      if (list.contains(document.activeElement)) refresh.focus();
      list.replaceChildren();
      status.className = "diff-error";
      status.textContent = errors.get((error as BridgeError | null)?.code ?? "") ?? "无法读取项目改动，请稍后刷新。";
    }
  }

  refresh.onclick = () => void read();
  return { available, current, open, clear };
}
