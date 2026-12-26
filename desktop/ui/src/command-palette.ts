import { supportsMethod } from "./protocol-helpers";
import { palettes } from "./appearance";
import { closeContextMenu } from "./context-menu";
import { matchText } from "./menu-motion";
import type { createComposer } from "./composer";
import type { createControlCenter } from "./control-center";
import { t } from "./i18n";
import { toolCallLabel } from "./tool-call";
import type { createInteractions } from "./interactions";
import { projectName } from "./navigation";
import { loadedTurns, type RootOutput } from "./output";
import type { ThreadSession } from "./session";
import type { OpenTree } from "./session-actions";
import { editorFocus } from "./settings-focus";
import { iconButton, starIcon } from "./star-icons";
import { element } from "./turn";
import { createReviewQueue, loadedChats, type LoadedChat } from "./review-queue";
import { keyName, layoutLabels, shortcutKey, shortcuts, type Layout, type Shortcut } from "./workbench-preferences";
import type { createWorkbench } from "./workbench";
import type { createWorkflowProgress } from "./workflow-progress";
import { permitted } from "./workflow-summaries";
import type { createWorkspaceStatus } from "./workspace-status";
import "./command-palette.css";

type Go = {
  openWorkspace(path: string): void;
  openTree: OpenTree;
  newConversation(path: string): void;
  focusDraft(): void;
  openProject(event: Event): void;
  enterProjectPath(): void;
  currentProject(): void;
  overview(): void;
  tasks(): void;
  failed(): void;
  turn(): void;
  changes(): void;
  progress: ReturnType<typeof createWorkflowProgress>;
  pendingTarget: ReturnType<typeof createInteractions>["pendingTarget"];
  focusLost(): void;
};
type Command = { id?: string; label: string; detail: string; run: (event: Event) => void; keywords?: string };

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
  const { preferences } = settings;
  const title = t("命令面板", "Command palette");
  const trigger = iconButton(document.querySelector<HTMLButtonElement>("#command-trigger")!, "search", t("搜索命令", "Search commands") + " (Ctrl+K / ⌘K)");
  const shortcut = element("kbd", "Ctrl K");
  shortcut.setAttribute("aria-hidden", "true");
  trigger.append(shortcut);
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
  const pin = element("button", "", "quiet icon command-pin");
  pin.append(starIcon("pin"));
  pin.type = "button";
  close.type = "button";
  const list = element("ul");
  list.id = "command-options";
  list.setAttribute("role", "listbox");
  list.setAttribute("aria-label", title);
  search.setAttribute("aria-controls", list.id);
  const empty = element("p", t("未找到匹配项", "No matches"));
  empty.setAttribute("role", "status");
  const hints = t("↑ ↓ 选择　 Enter 执行　 Esc 返回", "↑ ↓ Select　 Enter Run　 Esc Back");
  const help = element("p", hints);
  header.append(starIcon("search"), search, pin, close);
  panel.append(header, list, empty, help);
  overlay.append(panel);
  document.body.append(overlay);
  let previous: HTMLElement | null;
  let restoreEditor: ReturnType<typeof editorFocus>;
  let matches: Command[] = [];
  let openedWith = preferences?.value;
  let selected = -1;
  const visible = () => overlay.matches(":popover-open");
  const canNavigate = () => !document.querySelector("dialog:modal:not(#settings-panel)") && settings.canNavigate();
  const subtasks = document.querySelector<HTMLButtonElement>("#subtask-summary")!;
  const guidance = document.querySelector<HTMLButtonElement>("#guidance-trigger")!;
  const draft = document.querySelector<HTMLTextAreaElement>("#draft")!;
  const main = document.querySelector("main")!;
  let action = 0;
  const review = createReviewQueue(session, desk, go, canNavigate);

  function interrupt() {
    action++;
    review.interrupt();
  }
  for (const event of ["pointerdown", "input", "wheel"]) window.addEventListener(event, interrupt, true);
  window.addEventListener("blur", interrupt);

  function commands(query: string, wanted?: string) {
    const options: Command[] = [];
    const direct: Command[] = [];
    const { connection, workspace, generation, selectedTree } = session;
    const connected = connection.status === "connected";
    function work(run: (event: Event) => void) {
      return (event: Event) => settings.toWorkbench(() => {
        if (generation === session.generation && connection === session.connection && selectedTree === session.selectedTree
          && workspace === session.workspace && !document.querySelector("dialog:modal")) run(event);
      });
    }
    function shortcut(id: string, label: string, detail: string, available: () => boolean, run: () => void, keywords = "") {
      if (available()) options.push({ id, label, detail, keywords, run: work(() => {
        if (!available()) return;
        desk.show(desk.workflow ? "workflow" : "agent", true);
        document.querySelectorAll<HTMLElement>(".status-panel:popover-open").forEach(panel => panel.hidePopover());
        run();
      }) });
    }
    // A separate modal owns its draft or confirmation. Never dismiss it
    // indirectly, or invoke an action behind a disabled Settings directory.
    if (canNavigate()) {
      if (connected) {
        options.push({ id: "project", label: t("打开项目", "Open project"), detail: t("选择项目文件夹", "Choose a project folder"), run: work(go.openProject) });
        options.push({ id: "path", label: t("手动输入项目路径", "Enter project path manually"), detail: t("打开路径输入框", "Open path input"), run: work(go.enterProjectPath) });
        if (workspace) {
          const project = t("项目", "Project");
          const key = session.directoryKey(workspace);
          if (!session.worktreeCleaned) options.push({ id: "newChat", label: shortcuts.newChat, detail: projectName(workspace),
            run: work(() => {
              if (session.directoryKey(workspace) === key && !session.worktreeCleaned) go.newConversation(workspace);
            }) });
          shortcut("overview", shortcuts.overview, project, () => !!session.workspace, go.overview);
          const tree = () => !!session.root && connection.negotiated.capabilities.includes("core");
          shortcut("tasks", shortcuts.tasks, "Agent", tree, go.tasks,
            "当前任务 当前任务树 任务树 子任务 任务历史 本次执行 历次执行 主任务 子代理 根任务 本次记录 本次调用 当前调用 历次调用 工具调用 工具进度 工具结果 current task task tree subtasks task history execution history main task subagent root task call history tool call tool progress tool result");
          const call = /^(?:工具调用|tool calls?)\s*#?\s*([1-9]\d{0,18})$/.exec(query)?.[1];
          if (call && tree()) {
            // Only public labels from this on-screen tree. Never index tool text.
            const fold = document.querySelector<HTMLDetailsElement>(`.output-tools[data-tool-call="${call}"]`);
            if (fold) direct.push({ label: toolCallLabel(call), detail: fold.querySelector(".tool-action")!.textContent!,
              run: work(() => {
                if (!fold.isConnected) return;
                desk.show(desk.workflow ? "workflow" : "agent", true);
                const outer = fold.closest<HTMLDetailsElement>(".workflow-turn");
                if (outer) outer.open = true;
                fold.open = true;
                const summary = fold.querySelector("summary")!;
                summary.focus({ preventScroll: true });
                summary.scrollIntoView({ block: "center" });
              }) });
          }
          shortcut("changes", shortcuts.changes, "Git Diff", () => supportsMethod(connection.negotiated, "workspace_diff"), go.changes);
          shortcut("progress", t("群星进度", "Workflow progress"), t("群星进度", "Workflow progress"),
            () => session.workflowTree && !!selectedTree && !session.isRemoved(selectedTree) && connection.negotiated.capabilities.includes("workflows"), () => go.progress.open());
          shortcut("failed", t("定位首个失败子任务", "Go to first failed subtask"), t("任务树", "Task tree"),
            () => tree() && !subtasks.hidden && subtasks.classList.contains("has-failures"), go.failed,
            "定位首个失败任务 失败子任务 go to first failed task failed subtask");
          shortcut("guidance", t("打开运行中引导队列", "Open guidance queue"), "Agent",
            () => !!session.root && session.steeringGranted && !guidance.hidden && !guidance.disabled,
            () => guidance.click());
          shortcut("draft", shortcuts.draft, "Agent",
            () => !desk.workflow && !draft.disabled && !draft.readOnly, go.focusDraft);
          if (!document.getElementById("open-editor")!.hidden) options.push({
            id: "editor", label: t("在外部编辑器中打开", "Open in external editor"), detail: project, run: work(status.openEditor),
          });
          if (composer.canChooseModel()) options.push({
            id: "model", label: shortcuts.model, detail: "Agent", run: work(() => {
              if (!composer.canChooseModel()) return;
              desk.agent();
              composer.chooseModel();
            }),
          });
        }
      }
      for (const [id, label, keywords] of [
        ["agent", "Agent", "助手"],
        ["workflow", t("群星首页", "Stars home"), "群星首页 stars home"],
        ["usage", shortcuts.usage, "usage & quotas 用量与配额 模型用量 模型调用 model usage model calls token"],
      ] as const) {
        options.push({ id, label, keywords, detail: t("工作台", "Workbench"), run: work(() => desk.show(id)) });
      }
      if (session.supports("profiles")) options.push({ id: "profiles", label: t("角色", "Roles"), detail: t("群星", "Stars"),
        keywords: "群星 角色 恒星 行星 星球角色 主 Agent 主代理 子代理 stars roles profiles planet lead agent subagent", run: work(() => desk.manageProfiles()) });
      if (session.supports("workflows")) options.push({
        id: "chains", label: t("星链", "Chains"),
        keywords: "星链 工作流 新建自动化任务 新建任务 Chains Workflows New automation",
        detail: workspace && session.allows("workflow_start") && !session.worktreeCleaned
          ? t("群星 · 选择星链准备新任务", "Stars · Choose a chain for a new task") : t("群星", "Stars"),
        run: work(() => desk.select("chains")),
      });
      options.push({ id: "roleUsage", label: t("角色用量", "Role usage"), detail: shortcuts.usage,
        keywords: "角色用量 执行次数 调用次数 role usage executions calls", run: work(desk.roleUsage) });
      options.push({ id: "settings", label: shortcuts.settings, detail: "", run: () => document.getElementById("open-settings")!.click() });
      if (preferences) for (const id of Object.keys(layoutLabels) as Layout[]) {
        options.push({ id, label: shortcuts[id], detail: t("工作台", "Workbench"), run: () => preferences.apply(id) });
      }
      const aliases: Record<string, string> = {
        "settings-appearance": t("语言、配色与字体", "Language, themes and fonts"),
        "settings-workbench": t("布局、快捷键与输入区", "Layouts, shortcuts and composer"),
        "settings-about": t("版本与更新", "Version and updates"),
        "settings-manage": t("模型管理", "Manage models"),
      };
      document.querySelectorAll<HTMLButtonElement>("#settings-home button:enabled").forEach(button => {
        const label = button.textContent!.trim();
        if (button.id === "settings-edit-bindings") {
          options.push({ id: button.id, label, detail: t("Agent 选项 · 全局设置", "Agent options · Global settings"),
            keywords: "模型用途分配 模型绑定 用途绑定 主模型 子任务 网页 压缩 绘图 model assignments bindings defaults",
            run: () => settings.show(button) });
          return;
        }
        const keywords = button.id === "settings-appearance" ? "主题 强调色 导入 导出 布局密度 语言 字号 JSON theme accent import export density language"
          : button.id === "settings-about" ? "检查更新 自动更新 下载 版本 check for updates auto update download version" : "";
        options.push({ id: button.id, label, detail: [shortcuts.settings, aliases[button.id]].filter(Boolean).join(" · "), keywords, run: () => settings.show(button) });
      });
      if (connected && session.hasIndex) options.push({ id: "queue", label: review.title, detail: review.scope,
        keywords: "审阅 待办 失败 清单 待办与失败清单 review queue failed failures", run: work(review.open) });
      if (connected && (!wanted || wanted === "pending")) {
        const paths = new Map(Array.from(session.projects?.items ?? [], ([key, row]) => [key, row.workspace]));
        if (workspace) paths.set(session.directoryKey(workspace), workspace);
        for (const [key, path] of paths) {
          const project = session.projectFor(path);
          const label = [projectName(project?.project_root ?? path), project?.branch].filter(Boolean).join(" · ");
          options.push({
            label, detail: t("项目 · ", "Project · ") + path,
            run: work(() => {
              if (session.directoryKey(path) !== key) return;
              if (path === session.workspace) go.currentProject();
              else go.openWorkspace(path);
            }),
          });
        }
        // A Stars summary can be the only loaded route to this tree. Both
        // title search and exact ID must use that same checked directory.
        const chats = loadedChats(session, desk);
        const chatCommand = (id: string, chat: LoadedChat): Command => ({
          label: chat.label, detail: chat.detail, keywords: chat.summary?.workflow_name ?? "",
          run: work(() => { if (chat.valid()) go.openTree(id, { workspace: chat.path }); }),
        });
        const target = review.nextPending(chats);
        if (target) {
          const { id, detail } = target;
          const chat = chats.get(id);
          const key = session.directoryKey(workspace);
          const { panel, view } = main.dataset;
          options.splice(1, 0, { id: "pending", label: shortcuts.pending,
            keywords: "待处理 待审批 待回答 待决交互 待答 跳到下一项待处理 提问 问题 审批 回答 人工门 pending approval question answer human gate",
            detail, run(event) {
              if (!canNavigate()) return;
              const token = action;
              work(() => {
                if (token !== action || visible() || document.visibilityState === "hidden"
                  || main.dataset.panel !== panel || main.dataset.view !== view || session.selectedTree !== selectedTree
                  || session.workspace !== workspace || session.directoryKey(workspace) !== key) return;
                const current = review.pending(id, chat);
                if (!current || current.key !== target.key) return;
                if (selectedTree === id) desk.show(session.workflowTree ? "workflow" : "agent", true);
                current.open();
              })(event);
            } });
        }
        if (/^[0-9a-f]{32}$/.test(query) && !session.isRemoved(query)) {
          const known = chats.get(query);
          const key = session.directoryKey(workspace);
          if (known || workspace && !session.isWorkflow(query)) {
            direct.push({ label: t("按树 ID 打开会话", "Open conversation by tree ID"),
              detail: known?.detail ?? workspace + " · " + query,
              run: known ? chatCommand(query, known).run : work(() => {
                if (session.directoryKey(workspace) === key && !session.isRemoved(query) && !session.isWorkflow(query)) {
                  go.openTree(query, { workspace });
                }
              }) });
            chats.delete(query);
          }
          if (workspace && output.canReadTurn) direct.push({ label: t("按轮次 ID 阅读（当前会话）", "Read turn ID in this conversation"),
            detail: query, run: work(() => output.readTurn(query)) });
        }
        for (const [id, chat] of chats) options.push(chatCommand(id, chat));
        if (selectedTree && output.canReadTurn) for (const turn of loadedTurns(session, false)) {
          options.push({ label: t("阅读轮次 · ", "Read turn · ") + turn.detail, detail: turn.value, run: work(() => output.readTurn(turn.value)) });
        }
      }
    }
    const compact = document.documentElement.dataset.density === "compact";
    options.push({ id: "density", label: t("切换紧凑显示密度", "Toggle compact density"),
      detail: compact ? t("切换到标准", "Switch to comfortable") : t("切换到紧凑", "Switch to compact"),
      run: () => settings.appearance(compact ? "comfortable" : "compact") });
    const theme = t("切换配色", "Switch theme");
    for (const id of Object.keys(palettes) as (keyof typeof palettes)[]) {
      const [, zh, en] = palettes[id];
      options.push({ id: "theme-" + id, label: t(zh, en), detail: theme + " · " + id, keywords: zh + " " + en, run: () => settings.appearance(id) });
    }
    options.push({ id: "theme-system", label: t("跟随系统", "Follow system"), detail: theme, run: () => settings.appearance("system") });
    if (wanted) return options.filter(command => command.id === wanted);
    const pins = preferences?.value.pins ?? [];
    const rank = ({ id }: Command) => id && pins.includes(id) ? pins.indexOf(id) : pins.length;
    const filtered = options.map(command => ({ command, score: score(command, query) }))
      .filter(entry => Number.isFinite(entry.score)).sort((a, b) => a.score - b.score || rank(a.command) - rank(b.command));
    return [...direct, ...filtered.map(entry => entry.command)];
  }

  function select(index: number) {
    pin.hidden = true;
    if (!matches.length) return;
    list.children[selected]?.setAttribute("aria-selected", "false");
    selected = (index + matches.length) % matches.length;
    const option = list.children[selected];
    option.setAttribute("aria-selected", "true");
    search.setAttribute("aria-activedescendant", option.id);
    option.scrollIntoView({ block: "nearest" });
    const { id, label } = matches[selected];
    if (id && preferences?.canPin(id)) {
      const pinned = preferences.value.pins.includes(id);
      pin.hidden = false;
      pin.setAttribute("aria-pressed", String(pinned));
      pin.title = (pinned ? t("取消固定命令", "Unpin command") : t("固定命令", "Pin command")) + " · " + label;
      pin.setAttribute("aria-label", pin.title);
    }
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

  function run(index: number, event: Event) {
    const command = matches[index];
    if (!command || !visible()) return;
    dismiss();
    // Recheck availability, then run the original closure. A newer pending
    // item or another workspace must never silently replace the chosen one.
    if (command.id && !commands("", command.id).length) return;
    command.run(event);
  }

  function filter(keep?: string) {
    const query = search.value.trim().toLowerCase();
    matches = commands(query);
    const index = session.projects;
    const partial = permitted(session) || index?.partial || index?.truncated || index?.failed || index?.busy
      || Array.from(index?.items.values() ?? []).some(({ workspace }) => {
        const list = session.sessionsFor(workspace);
        return !list || list.truncated || list.partial || list.failed || list.busy;
      });
    help.textContent = partial ? t("仅搜索已加载的项目和会话。", "Searching loaded projects and chats only. ") + hints : hints;
    selected = -1;
    search.removeAttribute("aria-activedescendant");
    empty.hidden = matches.length > 0;
    list.replaceChildren(...matches.map((command, i) => {
      const { id, label, detail } = command;
      const option = element("li");
      option.id = "command-option-" + i;
      option.setAttribute("role", "option");
      option.setAttribute("aria-selected", "false");
      const name = matchText("bdi", label, query);
      const key = id && preferences?.value.keys[id as Shortcut];
      option.append(name, matchText("bdi", detail, query));
      if (key) option.append(element("kbd", keyName(key)));
      // The keyboard action is outside the listbox, on the selected option.
      // Give pointer users a direct hit target without nesting a tab stop.
      let mark: HTMLSpanElement | undefined;
      if (id && preferences?.canPin(id)) {
        mark = element("span", "", "command-pin-hit");
        const pinned = preferences.value.pins.includes(id);
        mark.append(starIcon("pin"));
        mark.setAttribute("aria-hidden", "true");
        mark.classList.toggle("pinned", pinned);
        mark.title = pinned ? t("取消固定命令", "Unpin command") : t("固定命令", "Pin command");
        if (pinned) option.setAttribute("aria-label", [t("已固定", "Pinned"), label, detail, key && keyName(key)].filter(Boolean).join(" · "));
        option.append(mark);
      }
      option.onmousedown = event => event.preventDefault();
      option.onclick = event => {
        if (event.detail > 1 || matches[i] !== command) return;
        if (mark?.contains(event.target as Node)) {
          select(i);
          pinSelected();
        } else run(i, event);
      };
      return option;
    }));
    list.scrollTop = 0;
    select(keep ? Math.max(0, matches.findIndex(command => command.id === keep)) : 0);
  }

  function pinSelected() {
    const id = matches[selected]?.id;
    if (!id || pin.hidden || !preferences) return;
    preferences.togglePin(id);
    filter(id);
    search.focus({ preventScroll: true });
  }

  function toggle() {
    if (visible()) return dismiss();
    closeContextMenu();
    openedWith = preferences?.value;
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
  pin.onclick = event => { if (event.detail <= 1) pinSelected(); };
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
  let composing = false;
  window.addEventListener("compositionstart", () => { composing = true; }, true);
  window.addEventListener("compositionend", () => { composing = false; }, true);
  window.addEventListener("blur", () => { composing = false; });
  window.addEventListener("keydown", event => {
    if (!event.repeat) interrupt();
    if (visible()) event.stopPropagation();
    if (composing || event.isComposing || event.keyCode === 229 || event.defaultPrevented) return;
    if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === "k") {
      event.preventDefault();
      event.stopPropagation();
      if (!event.repeat) toggle();
      return;
    }
    if (!visible()) {
      const key = shortcutKey(event);
      const editor = 'input, textarea, select, [contenteditable], [role="textbox"], dialog, [inert]';
      if (!key || !preferences || event.repeat || document.visibilityState === "hidden"
        || event.target instanceof HTMLElement && event.target.closest(editor) || document.activeElement?.closest(editor)
        || document.querySelector("dialog:modal, :popover-open")) return;
      const id = Object.keys(preferences.value.keys).find(id => preferences.value.keys[id as Shortcut] === key);
      if (!id) return;
      const [command] = commands("", id);
      if (!command) return;
      event.preventDefault();
      event.stopPropagation();
      command.run(event);
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      if (!event.repeat) dismiss();
    } else if (event.key === "Tab") {
      event.preventDefault();
      const stops = pin.hidden ? [search, close] : [search, pin, close];
      const index = stops.findIndex(item => item === document.activeElement);
      stops[(index + (event.shiftKey ? -1 : 1) + stops.length) % stops.length].focus();
    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      search.focus();
      select(selected + (event.key === "ArrowDown" ? 1 : -1));
    } else if (event.key === "Enter") {
      event.preventDefault();
      if (event.repeat || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;
      if (document.activeElement === close) dismiss();
      else if (document.activeElement === pin) pinSelected();
      else run(selected, event);
    }
  }, true);
  return () => {
    if (visible() && openedWith !== preferences?.value) dismiss();
    review.update();
  };
}
