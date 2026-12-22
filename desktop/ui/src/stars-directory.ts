import { compareBusinessIds, validBusinessId } from "./business-id";
import { bindContextMenu, closeContextMenu, menuButton, openContextMenu, type MenuItem } from "./context-menu";
import { locale, t } from "./i18n";
import type { ThreadSession } from "./session";
import { iconButton, starIcon } from "./star-icons";
import { createStarActions, resourceId, scopeLabels, type Resource } from "./stars-actions";
import { element } from "./turn";
import type { ProfileScope, ProfileWriteReceipt, WorkflowWriteReceipt } from "./types";
import { diagnosticText } from "./workflow-diagnostics";
import type { createWorkflowStart } from "./workflow-start";
import { presetLockKey } from "./workflow-presets";
import "./stars-directory.css";

export type RowView = "select" | "edit" | "source" | "restore" | "copy";
interface Directory<T extends Resource> {
  kind: "workflows" | "profiles";
  panel: HTMLElement;
  feedback?: HTMLElement;
  direct: ReturnType<typeof createWorkflowStart>["direct"];
  canWrite(): boolean;
  busy(): boolean;
  switchTo(next: () => void): void;
  menu(scope: ProfileScope, create: HTMLButtonElement): MenuItem[];
  page(scope: ProfileScope, after: string | undefined, current: () => boolean): Promise<{ rows: T[]; next: string | undefined }>;
  open(row: T, button: HTMLButtonElement, view: RowView): void;
  changed(row: T, receipt?: ProfileWriteReceipt | WorkflowWriteReceipt): void;
  clear(): void;
  filter?: HTMLSelectElement;
  beforeCreate?(): void;
  run?: (row: T) => void;
  unfinished?: (row: T) => string[];
  loadingRuns?: () => boolean;
  inspectRun?: (id: string) => void;
}

function key(row: Resource) {
  return JSON.stringify([row.scope, resourceId(row)]);
}

const pinStorage = "starscode.workflow-pins";

function savedPins() {
  try {
    const data = JSON.parse(localStorage.getItem(pinStorage) ?? "[]");
    if (Array.isArray(data) && data.every(key => typeof key === "string")) return new Set<string>(data);
  } catch { /* Local preferences are optional. */ }
  return new Set<string>();
}

export function createStarsDirectory<T extends Resource>(session: ThreadSession, options: Directory<T>) {
  const { kind, panel } = options;
  const roles = kind === "profiles";
  const root = document.getElementById(kind + "-directory")!;
  const tools = element("div", "", "line stars-tools");
  const search = roles ? element("input") : document.getElementById("runs-search") as HTMLInputElement;
  const create = iconButton(roles ? element("button", "", "quiet stars-new") : document.getElementById("new-workflow") as HTMLButtonElement,
    "plus", roles ? t("新建角色或选择预设", "New role or preset") : t("新建星链或选择预设", "New chain or preset"));
  create.setAttribute("aria-haspopup", "menu");
  const filter = iconButton(element("button", "", "quiet icon"), "tune", t("筛选范围", "Filter scope"));
  const layer = document.getElementById("stars-layer") as HTMLSelectElement;
  filter.setAttribute("aria-haspopup", "menu");
  const refreshLabel = t("刷新目录", "Refresh catalog");
  const list = element("div", "", "stars-list");
  list.id = kind + "-list";
  const status = element("p", "", "stars-status");
  status.setAttribute("role", "status");
  const warning = element("p", "", "stars-status stars-warning");
  warning.setAttribute("role", "status");
  const filters = element("div", "", "line stars-filters");
  if (options.filter) filters.append(options.filter);
  if (roles) {
    search.type = "search";
    search.placeholder = t("搜索角色", "Search roles");
    search.setAttribute("aria-label", search.placeholder);
    tools.append(search, filter, create);
    root.append(tools);
    const button = iconButton(element("button", "", "quiet icon"), "refresh", refreshLabel);
    button.onclick = refresh;
    filters.append(button);
  }
  root.append(status, warning, list);
  const archive = element("details", "", "stars-archive");
  let scope: ProfileScope | undefined;
  let active: T | undefined;
  let rows: T[] = [];
  let epoch = 0;
  let loading = false;
  let persistent: Set<string> | undefined;
  const temporary = new Set<string>();
  const pins = () => session.connection.status === "connected" && session.connection.negotiated.mode === "persistent"
    ? persistent ??= savedPins() : temporary;
  const pinKey = (row: T) => presetLockKey(session.workspace, row.scope, "workflow", resourceId(row));
  const pinned = (row: T) => !roles && pins().has(pinKey(row));
  let archived = false;
  const blocked = (row: T) => !!options.unfinished?.(row).length || !!options.loadingRuns?.();
  const feedback = options.feedback ?? panel;
  const actions = createStarActions<T>(session, feedback, options.direct,
    () => !root.hidden && !feedback.closest("[hidden]") && options.canWrite() && !options.busy(), blocked, options.switchTo,
    (row, receipt) => {
      options.changed(row, receipt);
      void reload(row);
    }, roles ? "profile" : "workflow", () => void reload());
  const buttons = () => Array.from(list.querySelectorAll<HTMLButtonElement>(".stars-row"))
    .filter(button => !button.closest("details:not([open])"));

  function select(row?: T) {
    active = row;
    list.querySelector("[aria-current]")?.removeAttribute("aria-current");
    if (row) Array.from(list.querySelectorAll<HTMLButtonElement>(".stars-row"))
      .find(button => button.value === key(row))?.setAttribute("aria-current", "true");
  }

  function item(row: T, ambiguous: boolean) {
    const line = element("li", "", "stars-item");
    const { connection, workspace } = session;
    const button = element("button", "", "quiet stars-row");
    button.value = key(row);
    const id = resourceId(row);
    const archived = row.state === "archived";
    button.dataset.state = row.state;
    const source = scopeLabels[row.scope];
    const override = row.shadowed_by && t("已被" + scopeLabels[row.shadowed_by] + "遮蔽", "Overridden by " + scopeLabels[row.shadowed_by]);
    const issue = "workflow_id" in row && row.diagnostic ? diagnosticText(row.diagnostic) : override;
    button.title = [row.display_name, (roles || ambiguous) && source, roles && id !== row.display_name && id, issue,
      roles && row.revision].filter(Boolean).join("\n");
    if (!archived && pinned(row)) {
      button.append(starIcon("pin"));
      button.setAttribute("aria-description", t("已置顶", "Pinned"));
    }
    const label = element("bdi", row.display_name);
    button.append(label);
    if (issue) {
      const warning = element("span", "!", "stars-warning");
      warning.setAttribute("aria-label", issue);
      button.append(warning);
    }
    if (roles || ambiguous) button.append(element("small", source));
    if (active && key(active) === button.value) button.setAttribute("aria-current", "true");
    const more = menuButton(t("操作 · ", "Actions · ") + row.display_name);
    const quick = element("div", "", "stars-quick");
    line.append(button, quick);
    const available = () => line.isConnected && !root.closest("[hidden]") && !loading && rows.includes(row)
      && session.connection === connection && session.workspace === workspace && session.supports(kind);
    const canWrite = () => available() && options.canWrite() && !actions.busy && !actions.locked(row);
    const prepare = (next: () => void) => options.switchTo(() => {
      if (!canWrite()) return;
      button.focus({ preventScroll: true });
      next();
    });
    function open(view: RowView) {
      if (available() && !actions.busy) options.open(row, button, view);
    }
    button.onclick = () => options.run && !archived ? run() : open("select");
    const runProblem = () => !session.allows("workflow_start") || actions.busy || actions.locked(row)
      ? t("请核对权限和待处理操作。", "Check access and pending actions.") : "";
    function run() {
      if (available()) options.switchTo(() => {
        if (available() && !runProblem()) {
          select(row);
          options.run?.(row);
        }
      });
    }
    quick.append(more);
    function rename() {
      if (!canWrite()) return;
      const field = element("input", "", "stars-rename");
      field.setAttribute("aria-label", t("重命名", "Rename"));
      const editor = actions.rename(row, (name, receipt) => {
        label.textContent = name;
        button.title = [name, source, issue, roles && receipt.revision].filter(Boolean).join("\n");
        if (line.isConnected && !options.busy()) options.changed(row, receipt);
      });
      if (!editor) return open("edit");
      field.value = editor.value;
      let composing = false;
      field.addEventListener("compositionstart", () => { composing = true; });
      field.addEventListener("compositionend", () => {
        composing = false;
        if (field.isConnected) editor.change(field.value, false);
      });
      function end() {
        field.remove();
        button.hidden = quick.hidden = false;
      }
      field.onblur = () => { if (!composing) editor.flush(); end(); };
      field.onkeydown = event => {
        if (event.isComposing || event.keyCode === 229 || event.repeat || !["Enter", "Escape"].includes(event.key)) return;
        event.preventDefault();
        event.stopPropagation();
        const name = field.value;
        if (event.key === "Enter" && !/\P{White_Space}/u.test(name)) {
          field.setCustomValidity(t("请填写名称。", "Enter a name."));
          field.reportValidity();
          return;
        }
        editor.flush();
        end();
        button.focus({ preventScroll: true });
      };
      field.oninput = event => {
        field.setCustomValidity("");
        editor.change(field.value, composing || (event as InputEvent).isComposing);
      };
      button.hidden = quick.hidden = true;
      line.append(field);
      field.focus({ preventScroll: true });
      field.select();
    }
    if (!archived) {
      button.setAttribute("aria-keyshortcuts", "F2 Delete Shift+F10");
      line.onkeydown = event => {
        if (!(event.target instanceof HTMLButtonElement) || event.isComposing || event.keyCode === 229 || event.defaultPrevented
            || event.shiftKey || event.altKey || event.ctrlKey || event.metaKey || event.repeat || !canWrite()) return;
        if (event.key !== "F2" && event.key !== "Delete") return;
        event.preventDefault();
        closeContextMenu();
        if (event.key === "F2") prepare(rename);
        else prepare(() => void actions.commit(row, "archive"));
      };
    }
    bindContextMenu(line, () => {
      const items: MenuItem[] = [];
      const disabled = canWrite() ? "" : t("请检查权限或先完成当前操作。", "Check access or finish the current action first.");
      if (!archived) {
        if (options.run) items.push({ label: t("准备任务", "Prepare task"), run, disabled: runProblem() });
        // The editor itself is the recovery path for an unknown save.
        const edit = options.canWrite() && !actions.busy ? "" : disabled;
        items.push({ label: t("编辑", "Edit"), run: () => open("edit"), disabled: edit },
          { label: t("重命名", "Rename"), shortcut: "F2", run: () => prepare(rename), disabled });
        if (!roles) items.push({ label: t("复制为新星链", "Duplicate chain"), disabled, run: () => open("copy") });
      } else items.push({ label: t("恢复", "Restore"), disabled,
        run: () => roles ? open("restore") : prepare(() => void actions.commit(row, "restore")) });
      items.push({ label: t("查看来源和版本", "View source and revision"), run: () => open("source") });
      if (!roles && !archived) {
        const set = pins();
        const id = pinKey(row);
        const wasPinned = set.has(id);
        items.push({ label: wasPinned ? t("取消置顶", "Unpin") : t("置顶", "Pin"), run() {
          if (!available() || pins() !== set) return;
          if (wasPinned) set.delete(id);
          else set.add(id);
          if (set === persistent) {
            try {
              const value = JSON.stringify([...set]);
              localStorage.setItem(pinStorage, value);
              if (localStorage.getItem(pinStorage) !== value) throw new Error();
              warning.textContent = "";
            } catch {
              warning.textContent = t("置顶更改仅在本窗口生效。", "Pin changes apply only in this window.");
            }
          }
          render();
        } });
      }
      if (!archived) items.push({ label: t("移至已归档", "Move to archive"), separator: true, shortcut: "Del", disabled,
        run: () => prepare(() => void actions.commit(row, "archive")) });
      const count = options.unfinished?.(row).length ?? 0;
      const reason = count ? t(count + " 个未结束实例", count + " unfinished runs")
        : options.loadingRuns?.() ? t("正在核查运行记录…", "Checking runs…") : "";
      items.push({ label: t("永久删除…", "Delete permanently…") + (reason ? " · " + reason : ""),
        danger: true, disabled: reason || disabled, run: () => prepare(() => void actions.commit(row, "delete")) });
      if (count) items.push({ label: t("查看运行实例", "View runs"), run() {
        const id = options.unfinished!(row)[0];
        if (id) options.inspectRun!(id);
      } });
      return { items, current: available };
    }, more);
    return line;
  }

  function render(replaced?: T) {
    const focused = document.activeElement;
    const before = buttons();
    const previous = focused?.closest(".stars-item")?.querySelector<HTMLButtonElement>(".stars-row");
    const position = previous ? before.indexOf(previous) : -1;
    const replacedIndex = replaced ? before.findIndex(button => button.value === key(replaced)) : -1;
    const scroll = list.scrollTop;
    const query = search.value.trim().toLocaleLowerCase(locale);
    const origin = options.filter?.value;
    const matches = rows.filter(row => (scope ? scope === row.scope : !row.shadowed_by)
      && (!origin || "profile_id" in row && (row.workflow_preset ?? "unmarked") === origin)
      && (!query || [resourceId(row), row.display_name].some(value => value.toLocaleLowerCase(locale).includes(query))));
    if (!roles) matches.sort((a, b) => Number(pinned(b)) - Number(pinned(a)));
    const names = new Set<string>();
    const duplicates = new Set<string>();
    for (const { display_name } of matches) {
      if (names.has(display_name)) duplicates.add(display_name);
      names.add(display_name);
    }
    const entry = (row: T) => item(row, duplicates.has(row.display_name));
    list.replaceChildren();
    function group(items: T[]) {
      const ul = element("ul");
      ul.append(...items.map(entry));
      return ul;
    }
    if (roles) {
      [t("恒星", "Stars"), t("行星", "Planets")].forEach((label, i) => {
        const items = matches.filter(row => row.state === "active" && "profile_id" in row && row.kind === (i ? "planet" : "star"));
        const heading = element("div", "", "line stars-group");
        heading.append(element("h3", label + " · " + items.length));
        if (!i) heading.append(filters);
        list.append(heading, group(items));
      });
      const inactive = matches.filter(row => row.state === "archived");
      archive.replaceChildren(element("summary", t("已归档", "Archived") + " · " + inactive.length), group(inactive));
      list.append(archive);
    } else {
      const items = matches.filter(row => row.state === (archived ? "archived" : "active"));
      list.append(group(items));
      if (!items.length && !status.textContent) list.append(element("p", query ? t("无匹配星链", "No matching chains")
        : archived ? t("暂无已归档星链", "No archived chains") : t("暂无星链，点 ＋ 新建", "Use + to create a chain"), "stars-status"));
    }
    const after = buttons();
    function neighbor(i: number) {
      const last = before[i];
      const same = after.find(button => button.value === last.value && button.dataset.state === last.dataset.state);
      const group = after.filter(button => button.dataset.state === last.dataset.state);
      const index = before.slice(0, i).filter(button => button.dataset.state === last.dataset.state).length;
      return same ?? group[Math.min(index, group.length - 1)] ?? after[0];
    }
    if (roles && replaced && !options.busy() && (!active || key(active) === key(replaced))) {
      const target = replacedIndex >= 0 ? neighbor(replacedIndex) : after.find(button => button.value === key(replaced));
      if (target && !root.closest("[hidden]")) target.click();
      else { select(); options.clear(); }
    }
    list.scrollTop = scroll;
    if (position >= 0) (neighbor(position) ?? search).focus({ preventScroll: true });
  }

  async function reload(replaced?: T) {
    const token = ++epoch;
    const { workspace, connection } = session;
    const current = () => token === epoch && session.workspace === workspace && session.connection === connection && session.supports(kind);
    if (!session.supports(kind)) {
      loading = false;
      rows = [];
      status.textContent = t("当前连接无法读取目录。", "Catalog access unavailable on this connection.");
      render();
      return;
    }
    const scopes: ProfileScope[] = workspace ? ["project", "workspace", "global"] : ["global"];
    loading = true;
    status.textContent = t("正在读取…", "Loading…");
    try {
      const pages = await Promise.all(scopes.map(async layer => {
        const result: T[] = [];
        let after: string | undefined;
        do {
          const page = await options.page(layer, after, current);
          if (!current()) return [];
          let last = after ?? "";
          for (const row of page.rows) {
            const id = resourceId(row);
            if (row.scope !== layer || !validBusinessId(id) || compareBusinessIds(id, last) <= 0
                || !/^[a-f0-9]{64}$/.test(row.revision) || !row.display_name.trim() || !["active", "archived"].includes(row.state)) throw new Error();
            last = id;
            result.push(row);
          }
          if (page.next !== undefined && (!page.rows.length || page.next !== last)) throw new Error();
          after = page.next;
        } while (after);
        return result;
      }));
      if (!current()) return;
      rows = pages.flat().sort((a, b) => compareBusinessIds(resourceId(a), resourceId(b)));
      // Refresh layering metadata without silently advancing a selected revision.
      if (active) {
        const original = active;
        active = rows.find(row => key(row) === key(original) && row.revision === original.revision) ?? original;
      }
      loading = false;
      status.textContent = "";
      render(replaced);
      actions.update(rows);
    } catch {
      if (!current()) return;
      loading = false;
      rows = [];
      status.textContent = t("无法读取目录，请刷新重试。", "Catalog unavailable. Refresh to retry.");
      render(replaced);
    }
  }

  function describeFilter() {
    filter.setAttribute("aria-pressed", String(!!scope));
    const label = filter.getAttribute("aria-label")!;
    filter.title = scope ? label + " · " + scopeLabels[scope] : label;
  }

  function reset(target?: ProfileScope) {
    actions.update();
    warning.textContent = "";
    select();
    rows = [];
    if (roles) search.value = "";
    if (options.filter) options.filter.value = "";
    scope = target;
    if (roles) {
      filter.hidden = !session.workspace;
      describeFilter();
    } else {
      layer.replaceChildren(new Option(t("当前生效", "Effective"), ""));
      for (const value of ["global", "workspace", "project"] as const) {
        if (value === "global" || session.workspace) layer.append(new Option(scopeLabels[value], value));
      }
      layer.value = scope ?? "";
    }
    list.scrollTop = 0;
    render();
    void reload();
  }

  function menu(source: HTMLButtonElement, items: MenuItem[]) {
    const { connection, workspace } = session;
    openContextMenu(source, { items, current: () => workspace === session.workspace && connection === session.connection });
  }
  filter.onclick = () => {
    const layers = ["", "global", "workspace", "project"] as const;
    const items: MenuItem[] = session.workspace ? layers.map(layer => ({
      label: (layer === (scope ?? "") ? "✓ " : "") + (layer ? scopeLabels[layer] : t("当前生效及归档", "Effective and archived")),
      run() {
        scope = layer || undefined;
        describeFilter();
        render();
      },
    })) : [];
    menu(filter, items);
  };
  create.onclick = () => {
    options.beforeCreate?.();
    menu(create, options.menu(scope ?? "global", create));
  };
  function refresh() { if (!actions.busy) void reload(options.busy() ? undefined : active); }
  if (roles) {
    search.oninput = () => render();
    search.onkeydown = event => {
      if (event.key === "Escape" && !event.isComposing) {
        event.preventDefault();
        search.value = "";
        render();
      }
    };
  } else layer.onchange = () => {
    scope = (layer.value || undefined) as ProfileScope | undefined;
    render();
  };
  if (options.filter) options.filter.onchange = () => render();
  list.onkeydown = event => {
    if (!(event.target instanceof HTMLButtonElement) || event.isComposing || event.defaultPrevented) return;
    const visible = buttons();
    const i = visible.indexOf(event.target);
    if (i < 0) return;
    const next = event.key === "Home" ? visible[0] : event.key === "End" ? visible.at(-1)
      : event.key === "ArrowDown" ? visible[i + 1] : event.key === "ArrowUp" ? visible[i - 1] : undefined;
    if (next) { event.preventDefault(); next.focus(); }
  };
  function restore(row: T) {
    if (!roles && row.state === "archived" && !loading && !actions.busy && !actions.locked(row)
        && rows.some(item => key(item) === key(row) && item.revision === row.revision && item.state === row.state)) {
      options.switchTo(() => void actions.commit(row, "restore"));
    }
  }
  function duplicate(source: string, label: string) {
    const occupied = new Set([source, label, ...rows.flatMap(item => [resourceId(item), item.display_name])]);
    for (let i = 1; ; i++) {
      const suffix = t(" 副本", " copy") + (i === 1 ? "" : " " + i);
      const name = label + suffix;
      const id = [...source].slice(0, 64 - suffix.length).join("") + suffix;
      if (!occupied.has(id) && !occupied.has(name)) return { id, name };
    }
  }
  return { reset, reload, select, create, search, restore, duplicate, get scope() { return scope; },
    filter(showArchived: boolean) { archived = showArchived; render(); },
    get active() { return active; }, get busy() { return actions.busy; } };
}
