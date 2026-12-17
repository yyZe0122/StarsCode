import { palettes } from "./appearance";
import type { createComposer } from "./composer";
import type { createControlCenter } from "./control-center";
import { t } from "./i18n";
import { projectName, shortId } from "./navigation";
import { loadedTurns, type RootOutput } from "./output";
import type { ThreadSession } from "./session";
import { editorFocus } from "./settings-focus";
import { iconButton, starIcon } from "./star-icons";
import { element } from "./turn";
import type { createWorkbench } from "./workbench";
import type { createWorkspaceStatus } from "./workspace-status";
import "./command-palette.css";

type Go = {
  openWorkspace(path: string): void;
  openTree(id: string): void;
  newConversation(): void;
  openProject(): void;
  currentProject(): void;
};
type Command = { label: string; detail: string; run: () => void; keywords?: string };

function score(command: Command, query: string) {
  const text = [command.label, command.detail, command.keywords].join(" ").toLowerCase();
  const match = text.indexOf(query);
  if (match !== -1) return match;
  let from = 0;
  for (const c of query) {
    if (c === " ") continue;
    const i = text.indexOf(c, from);
    if (i < 0) return Infinity;
    from = i + 1;
  }
  return 1000 + from;
}

export function createCommandPalette(session: ThreadSession, desk: ReturnType<typeof createWorkbench>,
  settings: ReturnType<typeof createControlCenter>, composer: ReturnType<typeof createComposer>, output: RootOutput,
  status: ReturnType<typeof createWorkspaceStatus>, go: Go) {
  const title = t("命令面板", "Command palette");
  const trigger = iconButton(document.querySelector<HTMLButtonElement>("#command-trigger")!, "search", title + " (Ctrl+K / ⌘K)");
  const overlay = element("div");
  overlay.id = "command-palette";
  overlay.popover = "manual";
  overlay.setAttribute("role", "dialog");
  overlay.setAttribute("aria-modal", "true");
  overlay.setAttribute("aria-label", title);
  const panel = element("div", "", "command-body");
  const header = element("div", "", "line");
  const search = element("input");
  search.autocomplete = "off";
  search.spellcheck = false;
  search.placeholder = t("搜索命令、项目、会话，或粘贴树 / 轮次 ID", "Search commands, projects, chats or paste a tree / turn ID");
  search.setAttribute("role", "combobox");
  search.setAttribute("aria-label", search.placeholder);
  search.setAttribute("aria-expanded", "true");
  search.setAttribute("aria-autocomplete", "list");
  const close = iconButton(element("button", "", "quiet icon"), "close", t("关闭 (Esc)", "Close (Esc)"));
  close.type = "button";
  const list = element("ul");
  list.id = "command-options";
  list.setAttribute("role", "listbox");
  list.setAttribute("aria-label", title);
  search.setAttribute("aria-controls", list.id);
  const empty = element("p", t("未找到匹配项", "No matches"));
  empty.setAttribute("role", "status");
  const help = element("p", t("↑ ↓ 选择　 Enter 执行　 Esc 返回", "↑ ↓ Select　 Enter Run　 Esc Back"));
  header.append(starIcon("search"), search, close);
  panel.append(header, list, empty, help);
  overlay.append(panel);
  document.body.append(overlay);
  let previous: HTMLElement | null;
  let restoreEditor: ReturnType<typeof editorFocus>;
  let matches: Command[] = [];
  let selected = -1;
  const visible = () => overlay.matches(":popover-open");

  function commands(query: string) {
    const options: Command[] = [];
    const direct: Command[] = [];
    const { connection, workspace, generation, selectedTree } = session;
    const connected = connection.status === "connected";
    function work(run: () => void) {
      return () => settings.toWorkbench(() => {
        if (generation === session.generation && connection === session.connection && !document.querySelector("dialog:modal")) run();
      });
    }
    function chat(run: () => void) {
      return work(() => { desk.agent(); run(); });
    }
    // A separate modal owns its draft or confirmation. Never dismiss it
    // indirectly, or invoke an action behind a disabled Settings directory.
    if (!document.querySelector("dialog:modal:not(#settings-panel)") && settings.canNavigate()) {
      if (connected) {
        options.push({ label: t("打开项目", "Open project"), detail: t("选择目录或输入路径", "Choose a folder or enter a path"), run: chat(go.openProject) });
        if (workspace) {
          const project = t("项目", "Project");
          options.push({ label: t("新对话", "New conversation"), detail: projectName(workspace), run: chat(go.newConversation) });
          options.push({ label: t("项目与会话状态", "Workspace and session status"), detail: project,
            run: chat(() => document.getElementById("status-card")!.showPopover()) });
          if (!document.getElementById("open-editor")!.hidden) options.push({
            label: t("在外部编辑器中打开", "Open in external editor"), detail: project, run: chat(status.openEditor),
          });
          if (composer.canChooseModel()) options.push({
            label: t("切换模型 / 推理强度", "Switch model / reasoning effort"), detail: "Agent", run: chat(composer.chooseModel),
          });
          if (/^[0-9a-f]{32}$/.test(query)) {
            direct.push({ label: t("按树 ID 打开会话", "Open conversation by tree ID"), detail: query, run: chat(() => go.openTree(query)) });
            if (output.canReadTurn) direct.push({ label: t("按轮次 ID 阅读（当前会话）", "Read turn ID in this conversation"),
              detail: query, run: chat(() => output.readTurn(query)) });
          }
        }
      }
      for (const [id, label] of [["agent", "Agent"], ["workflow", t("群星", "Workflows")],
        ["profile", t("恒星与行星", "Stars and planets")], ["usage", t("用量与配额", "Usage & Quotas")]] as const) {
        options.push({ label, detail: t("工作台", "Workbench"), run: work(() => desk.show(id)) });
      }
      options.push({ label: t("设置", "Settings"), detail: "", run: () => document.getElementById("open-settings")!.click() });
      const aliases: Record<string, string> = {
        "settings-appearance": t("常规 · 语言与字体", "General · Language and fonts"),
        "settings-edit-bindings": t("模型绑定", "Model bindings"),
        "settings-manage": t("模型管理", "Manage models"),
      };
      document.querySelectorAll<HTMLButtonElement>("#settings-home button:enabled").forEach(button => {
        const label = button.textContent!.trim();
        options.push({ label, detail: [t("设置", "Settings"), aliases[button.id]].filter(Boolean).join(" · "), run: () => settings.show(button) });
      });
      if (connected) {
        const paths = new Set([workspace, ...Array.from(session.projects?.items.values() ?? [], item => item.workspace)]);
        for (const path of paths) if (path) options.push({
          label: projectName(path), detail: t("项目 · ", "Project · ") + path,
          run: chat(() => path === session.workspace ? go.currentProject() : go.openWorkspace(path)),
        });
        for (const [id, row] of session.sessions?.items ?? []) options.push({
          label: "title" in row ? row.title : shortId(id), detail: t("会话 · ", "Chat · ") + id, run: chat(() => go.openTree(id)),
        });
        if (selectedTree && output.canReadTurn) for (const turn of loadedTurns(session, false)) {
          options.push({ label: t("阅读轮次 · ", "Read turn · ") + turn.detail, detail: turn.value, run: chat(() => output.readTurn(turn.value)) });
        }
      }
    }
    const theme = t("切换配色", "Switch theme");
    for (const id of Object.keys(palettes) as (keyof typeof palettes)[]) {
      const [, zh, en] = palettes[id];
      options.push({ label: t(zh, en), detail: theme + " · " + id, keywords: zh + " " + en, run: () => settings.appearance(id) });
    }
    options.push({ label: t("跟随系统", "Follow system"), detail: theme, run: () => settings.appearance("system") });
    const filtered = options.map(command => ({ command, score: score(command, query) }))
      .filter(entry => Number.isFinite(entry.score)).sort((a, b) => a.score - b.score);
    return [...direct, ...filtered.map(entry => entry.command)];
  }

  function select(index: number) {
    if (!matches.length) return;
    list.children[selected]?.setAttribute("aria-selected", "false");
    selected = (index + matches.length) % matches.length;
    const option = list.children[selected];
    option.setAttribute("aria-selected", "true");
    search.setAttribute("aria-activedescendant", option.id);
    option.scrollIntoView({ block: "nearest" });
  }

  function dismiss() {
    if (!visible()) return;
    overlay.hidePopover();
    document.body.append(overlay);
    matches = [];
    list.replaceChildren();
    search.value = "";
    if (previous?.isConnected) previous.focus({ preventScroll: true });
    if ((document.activeElement === document.body || document.activeElement !== previous) && !restoreEditor?.()) {
      const modal = document.querySelector<HTMLDialogElement>("dialog:modal:not(:has(dialog:modal))");
      const fallback = modal?.querySelector<HTMLElement>("#settings-title") ?? modal?.querySelector<HTMLElement>("[autofocus], button:enabled");
      (fallback ?? modal ?? trigger).focus({ preventScroll: true });
    }
    previous = null;
    restoreEditor = undefined;
  }

  function run(index: number) {
    const command = matches[index];
    if (!command) return;
    dismiss();
    command.run();
  }

  function filter() {
    matches = commands(search.value.trim().toLowerCase());
    selected = -1;
    search.removeAttribute("aria-activedescendant");
    empty.hidden = matches.length > 0;
    list.replaceChildren(...matches.map(({ label, detail }, i) => {
      const option = element("li");
      option.id = "command-option-" + i;
      option.setAttribute("role", "option");
      option.setAttribute("aria-selected", "false");
      option.append(element("bdi", label), element("bdi", detail));
      option.onmousedown = event => event.preventDefault();
      option.onclick = () => run(i);
      return option;
    }));
    list.scrollTop = 0;
    select(0);
  }

  function toggle() {
    if (visible()) return dismiss();
    previous = document.activeElement as HTMLElement | null;
    restoreEditor = editorFocus(previous);
    // Keep an existing popover (and the exact triggering input) alive.
    // A manual top layer can also sit inside an existing modal dialog.
    const parent = previous?.closest(":popover-open, dialog:modal") ?? document.body;
    parent.append(overlay);
    overlay.showPopover();
    search.value = "";
    search.focus({ preventScroll: true });
    filter();
  }
  close.onclick = dismiss;
  overlay.onclick = event => {
    event.stopPropagation();
    if (event.target === overlay) dismiss();
  };
  search.oninput = event => {
    event.stopPropagation();
    filter();
  };
  search.onchange = event => event.stopPropagation();
  trigger.onclick = toggle;
  window.addEventListener("focusin", event => {
    if (visible() && !overlay.contains(event.target as Node)) search.focus({ preventScroll: true });
  }, true);
  window.addEventListener("keydown", event => {
    if (visible()) event.stopPropagation();
    if (event.isComposing || event.keyCode === 229) return;
    if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === "k") {
      event.preventDefault();
      event.stopPropagation();
      if (!event.repeat) toggle();
      return;
    }
    if (!visible()) return;
    if (event.key === "Escape") {
      event.preventDefault();
      if (!event.repeat) dismiss();
    } else if (event.key === "Tab") {
      event.preventDefault();
      (document.activeElement === search ? close : search).focus();
    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      search.focus();
      select(selected + (event.key === "ArrowDown" ? 1 : -1));
    } else if (event.key === "Enter") {
      event.preventDefault();
      if (event.repeat) return;
      if (document.activeElement === close) dismiss();
      else run(selected);
    }
  }, true);
}
