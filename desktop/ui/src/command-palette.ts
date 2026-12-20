import { supportsMethod } from "./protocol-helpers";
import { palettes } from "./appearance";
import { closeContextMenu } from "./context-menu";
import type { createComposer } from "./composer";
import type { createControlCenter } from "./control-center";
import { t } from "./i18n";
import type { createInteractions } from "./interactions";
import { projectName, shortId } from "./navigation";
import { loadedTurns, type RootOutput } from "./output";
import type { ThreadSession } from "./session";
import type { OpenTree } from "./session-actions";
import { editorFocus } from "./settings-focus";
import { iconButton, starIcon } from "./star-icons";
import { element } from "./turn";
import type { WorkflowSessionSummary } from "./types";
import type { createWorkbench } from "./workbench";
import type { createWorkflowProgress } from "./workflow-progress";
import { graphStatus, needsAttention, permitted } from "./workflow-summaries";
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
  changes(): void;
  progress: ReturnType<typeof createWorkflowProgress>;
  pendingTarget: ReturnType<typeof createInteractions>["pendingTarget"];
  focusLost(): void;
};
type Command = { label: string; detail: string; run: (event: Event) => void; keywords?: string };
type Chat = Command & { path: string; project: string; valid: () => boolean; summary: WorkflowSessionSummary | undefined };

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
  const trigger = iconButton(document.querySelector<HTMLButtonElement>("#command-trigger")!, "search", t("搜索命令", "Search commands") + " (Ctrl+K / ⌘K)");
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
  const shortcuts = t("↑ ↓ 选择　 Enter 执行　 Esc 返回", "↑ ↓ Select　 Enter Run　 Esc Back");
  const help = element("p", shortcuts);
  header.append(starIcon("search"), search, close);
  panel.append(header, list, empty, help);
  overlay.append(panel);
  document.body.append(overlay);
  let previous: HTMLElement | null;
  let restoreEditor: ReturnType<typeof editorFocus>;
  let matches: Command[] = [];
  let selected = -1;
  const visible = () => overlay.matches(":popover-open");
  const canNavigate = () => !document.querySelector("dialog:modal:not(#settings-panel)") && settings.canNavigate();
  const subtasks = document.querySelector<HTMLButtonElement>("#subtask-summary")!;
  const guidance = document.querySelector<HTMLButtonElement>("#guidance-trigger")!;
  const draft = document.querySelector<HTMLTextAreaElement>("#draft")!;
  const main = document.querySelector("main")!;
  let action = 0;
  let afterOpen: (() => void) | undefined;

  function interrupt() {
    action++;
    afterOpen = undefined;
  }
  for (const event of ["pointerdown", "input", "wheel"]) window.addEventListener(event, interrupt, true);
  window.addEventListener("blur", interrupt);

  function available(id: string, path: string, stars: boolean) {
    return !!id && session.canManage(path) && !session.isRemoved(id) && !session.deletingTree(id)
      && !session.isArchived(id) && (!stars || permitted(session));
  }

  function openPending(id: string, path: string, state: WorkflowSessionSummary["status"] | "unresolved") {
    const stars = session.isWorkflow(id);
    go.openTree(id, { workspace: path });
    if (session.selectedTree !== id || session.workspace !== path) return;
    if (stars) go.progress.reveal();
    else document.getElementById("output-scroll")!.focus({ preventScroll: true });
    if (stars && state !== "waiting") return;

    // A list has no request ID. Only the initial sync can hand focus from
    // this navigation to the first verified card or the lost-turn notice.
    const { connection, generation } = session;
    const key = session.directoryKey(path);
    const origin = document.activeElement;
    afterOpen = () => {
      if (connection !== session.connection || generation !== session.generation || session.selectedTree !== id
        || session.workspace !== path || session.directoryKey(path) !== key || session.workflowTree !== stars
        || !available(id, path, stars) || session.root?.archived_at || document.activeElement !== origin || document.querySelector("dialog:modal")
        || document.visibilityState === "hidden" || main.dataset.panel !== (stars ? "workflow" : "agent")) return interrupt();
      if (session.loading || session.subscribed && !session.caughtUp) return;
      afterOpen = undefined;
      if (state === "waiting") pending(id, undefined, true)?.open();
      else if (session.unresolvedTree(id)) go.focusLost();
    };
  }

  // Check the head of the actual target. A newer confirmed head can
  // outlive its list page, while a missing row alone retires nothing.
  function currentHead(source: Pick<WorkflowSessionSummary, "tree_id" | "head_seq">) {
    return session.actionTarget(session.workspace, source, () => session.selectedTree === source.tree_id)?.current();
  }

  function pending(id: string, chat?: Chat, firstCard = false) {
    const here = id === session.selectedTree;
    const path = here ? session.workspace : chat?.path ?? "";
    const stars = session.isWorkflow(id);
    if (!available(id, path, stars)) return;
    if (!here) {
      if (!chat?.valid()) return;
      if (stars) {
        const row = chat.summary;
        if (!row || row.archived_at || !needsAttention(row.status)) return;
        return { key: row, wrap: false, open: () => openPending(id, path, row.status) };
      }
      const state = session.statusFor(id, path)?.state;
      if (state !== "waiting" && state !== "unresolved") return;
      return { key: state, wrap: false, open: () => openPending(id, path, state) };
    }
    if (session.root?.archived_at) return;
    // A newer summary can retire the displayed graph or card before either
    // subscription catches up. The palette's original row may already be gone.
    const row = stars ? desk.summary(id) : undefined;
    if (row && (row.archived_at || row.workspace_key !== session.directoryKey(path))) return;
    const view = stars ? go.progress.current : undefined;
    const graph = view && (!row || BigInt(view.head_seq) >= BigInt(row.head_seq)) ? view : undefined;
    const workflow = graph ?? row;
    const root = session.caughtUp ? session.root : null;
    const live = root && (!workflow || BigInt(root.head_seq) >= BigInt(workflow.head_seq));
    if (live && root.pending.length && currentHead(root)) {
      const card = go.pendingTarget(firstCard);
      if (card) return card;
    }
    if (firstCard) return;
    if (!stars) {
      if (session.loading || session.sessions?.stale || !session.unresolvedTree(id)) return;
      return { key: "unresolved", wrap: true, open: go.focusLost };
    }
    if (!graph && (!chat?.valid() || chat.summary !== row)) return;
    const state = graph ? graphStatus(graph, session) : row?.status;
    if (!state || !needsAttention(state) || state === "waiting" && live) return;
    // Unknown offers only the existing status check, with no decision to target.
    if (state !== "unknown" && !currentHead(workflow!)) return;
    const panel = document.getElementById("workflow-progress")!;
    return { key: workflow, wrap: !panel.hidden && !!panel.getClientRects().length, open: go.progress.reveal };
  }

  function nextPending(chats: Map<string, Chat>) {
    const id = session.selectedTree;
    const local = pending(id, chats.get(id));
    if (!local || local.wrap) {
      const ids = [...chats.keys()];
      const start = ids.indexOf(id) + 1;
      for (let i = 0; i < ids.length; i++) {
        const next = ids[(start + i) % ids.length];
        if (next === id) continue;
        const chat = chats.get(next)!;
        const item = pending(next, chat);
        if (item) return { id: next, key: item.key, detail: chat.project + " · " + chat.label };
      }
    }
    if (local) return { id, key: local.key, detail: t("当前会话", "Current conversation") };
  }

  function commands(query: string) {
    const options: Command[] = [];
    const direct: Command[] = [];
    const { connection, workspace, generation, selectedTree } = session;
    const connected = connection.status === "connected";
    function work(run: (event: Event) => void) {
      return (event: Event) => settings.toWorkbench(() => {
        if (generation === session.generation && connection === session.connection && !document.querySelector("dialog:modal")) run(event);
      });
    }
    function chat(run: (event: Event) => void) {
      return work(event => { desk.agent(); run(event); });
    }
    function shortcut(label: string, detail: string, available: () => boolean, run: () => void) {
      if (available()) options.push({ label, detail, run: work(() => {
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
        options.push({ label: t("打开项目", "Open project"), detail: t("选择项目文件夹", "Choose a project folder"), run: work(go.openProject) });
        options.push({ label: t("手动输入项目路径", "Enter project path manually"), detail: t("打开路径输入框", "Open path input"), run: work(go.enterProjectPath) });
        if (workspace) {
          const project = t("项目", "Project");
          const key = session.directoryKey(workspace);
          if (!session.worktreeCleaned) options.push({ label: t("新对话", "New conversation"), detail: projectName(workspace),
            run: work(() => {
              if (session.directoryKey(workspace) === key && !session.worktreeCleaned) go.newConversation(workspace);
            }) });
          shortcut(t("打开项目与会话概览", "Open project and session overview"), project, () => !!session.workspace, go.overview);
          const tree = () => !!session.root && connection.negotiated.capabilities.includes("core");
          shortcut(t("打开任务树", "Open task tree"), "Agent", tree, go.tasks);
          shortcut(t("查看项目改动", "Review project changes"), "Git Diff", () => supportsMethod(connection.negotiated, "workspace_diff"), go.changes);
          shortcut(t("群星进度", "Workflow progress"), t("群星进度", "Workflow progress"),
            () => session.workflowTree && !!selectedTree && !session.isRemoved(selectedTree) && connection.negotiated.capabilities.includes("workflows"), () => go.progress.open());
          shortcut(t("定位首个失败任务", "Go to first failed task"), t("任务树", "Task tree"),
            () => tree() && !subtasks.hidden && subtasks.classList.contains("has-failures"), go.failed);
          shortcut(t("打开运行中引导队列", "Open guidance queue"), "Agent",
            () => !!session.root && session.steeringGranted && !guidance.hidden && !guidance.disabled,
            () => guidance.click());
          shortcut(t("聚焦聊天输入框", "Focus chat input"), "Agent",
            () => !desk.workflow && !draft.disabled && !draft.readOnly, go.focusDraft);
          if (!document.getElementById("open-editor")!.hidden) options.push({
            label: t("在外部编辑器中打开", "Open in external editor"), detail: project, run: work(status.openEditor),
          });
          if (composer.canChooseModel()) options.push({
            label: t("切换模型 / 推理强度", "Switch model / reasoning effort"), detail: "Agent", run: chat(composer.chooseModel),
          });
        }
      }
      for (const [id, label] of [["agent", "Agent"], ["workflow", t("群星首页", "Stars home")],
        ["usage", t("用量与配额", "Usage & Quotas")]] as const) {
        options.push({ label, detail: t("工作台", "Workbench"), run: work(() => desk.show(id)) });
      }
      if (session.supports("profiles")) options.push({ label: t("角色", "Roles"), detail: t("群星", "Stars"), keywords: "星球角色", run: work(() => desk.manageProfiles()) });
      if (session.supports("workflows")) options.push({
        label: t("工作流", "Workflows"),
        keywords: "星链工作流 新建自动化任务 新建任务 Chains New automation",
        detail: workspace && session.allows("workflow_start") && !session.worktreeCleaned
          ? t("群星 · 选择工作流准备新任务", "Stars · Choose a workflow for a new task") : t("群星", "Stars"),
        run: work(() => desk.select("chains")),
      });
      options.push({ label: t("角色用量", "Role usage"), detail: t("用量与配额", "Usage & Quotas"), run: work(desk.roleUsage) });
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
        const chats = new Map<string, Chat>();
        function add(id: string, title: string, path: string, stars: boolean, current: () => boolean, summary?: WorkflowSessionSummary) {
          const key = session.directoryKey(path);
          const valid = () => !session.isRemoved(id) && (stars ? permitted(session) : session.hasIndex)
            && session.directoryKey(path) === key && current();
          if (!valid()) return;
          const project = session.projectFor(path);
          const label = [projectName(project?.project_root ?? path), project?.branch].filter(Boolean).join(" · ");
          chats.set(id, {
            label: title, detail: [stars ? t("群星", "Stars") : "Agent", label, path, id].join(" · "), keywords: summary?.workflow_name ?? "",
            path, project: label, valid, summary,
            run: work(() => { if (valid()) go.openTree(id, { workspace: path }); }),
          });
        }
        for (const list of session.loadedSessions) for (const [id, row] of list.items) {
          add(id, "title" in row ? row.title : shortId(id), row.workspace, row.tree_kind === "workflow" || session.isWorkflow(id),
            () => !list.stale && session.sessionsFor(row.workspace) === list && list.items.get(id) === row && !session.isArchived(id));
        }
        if (permitted(session)) for (const { row, current } of desk.conversations()) {
          add(row.tree_id, row.title, row.workspace, true, current, row);
        }
        const target = nextPending(chats);
        if (target) {
          const { id, detail } = target;
          const chat = chats.get(id);
          const key = session.directoryKey(workspace);
          const { panel, view } = main.dataset;
          options.splice(1, 0, { label: t("跳到下一项待处理", "Jump to next pending item"), keywords: "待处理 pending",
            detail, run(event) {
              if (!canNavigate()) return;
              const token = action;
              work(() => {
                if (token !== action || visible() || document.visibilityState === "hidden"
                  || main.dataset.panel !== panel || main.dataset.view !== view || session.selectedTree !== selectedTree
                  || session.workspace !== workspace || session.directoryKey(workspace) !== key) return;
                const current = pending(id, chat);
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
              run: known?.run ?? work(() => {
                if (session.directoryKey(workspace) === key && !session.isRemoved(query) && !session.isWorkflow(query)) {
                  go.openTree(query, { workspace });
                }
              }) });
            chats.delete(query);
          }
          if (workspace && output.canReadTurn) direct.push({ label: t("按轮次 ID 阅读（当前会话）", "Read turn ID in this conversation"),
            detail: query, run: work(() => output.readTurn(query)) });
        }
        for (const command of chats.values()) options.push(command);
        if (selectedTree && output.canReadTurn) for (const turn of loadedTurns(session, false)) {
          options.push({ label: t("阅读轮次 · ", "Read turn · ") + turn.detail, detail: turn.value, run: work(() => output.readTurn(turn.value)) });
        }
      }
    }
    const compact = document.documentElement.dataset.density === "compact";
    options.push({ label: t("切换紧凑显示密度", "Toggle compact density"),
      detail: compact ? t("切换到标准", "Switch to comfortable") : t("切换到紧凑", "Switch to compact"),
      run: () => settings.appearance(compact ? "comfortable" : "compact") });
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

  function run(index: number, event: Event) {
    const command = matches[index];
    if (!command) return;
    dismiss();
    command.run(event);
  }

  function filter() {
    matches = commands(search.value.trim().toLowerCase());
    const index = session.projects;
    const partial = permitted(session) || index?.partial || index?.truncated || index?.failed || index?.busy
      || Array.from(index?.items.values() ?? []).some(({ workspace }) => {
        const list = session.sessionsFor(workspace);
        return !list || list.truncated || list.partial || list.failed || list.busy;
      });
    help.textContent = partial ? t("仅搜索已加载的项目和会话。", "Searching loaded projects and chats only. ") + shortcuts : shortcuts;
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
      option.onclick = event => run(i, event);
      return option;
    }));
    list.scrollTop = 0;
    select(0);
  }

  function toggle() {
    if (visible()) return dismiss();
    closeContextMenu();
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
    if (!event.repeat) interrupt();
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
      else run(selected, event);
    }
  }, true);
  return () => afterOpen?.();
}
