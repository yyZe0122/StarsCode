import { t, locale } from "./i18n";
import { createChoice, type ChoiceItem } from "./choice";
import { failureFields, failureInfo, receipt } from "./failure";
import { bindContextMenu, contextMenuInside, copyItem, disclosureItem } from "./context-menu";
import { DiagnosticsStream, logComponents, logLevels, tailLimit } from "./diagnostics-stream";
import type { DiagnosticsChange, DiagnosticsRow, DiagnosticsView } from "./diagnostics-stream";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { ConnectionState, LogsError } from "./types";
import "./diagnostics.css";
import "./reference-choices.css";

const logTime = new Intl.DateTimeFormat(locale, {
  timeZone: "UTC", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
});

const problems: Partial<Record<LogsError["code"], string>> = {
  version_mismatch: t("日志专线需要 IPC 2.0", "The log connection requires IPC 2.0"),
  unsupported_command: t("本机 Core 未授予 diagnostics 能力",
    "The local Core did not grant diagnostics"),
  diagnostics_unavailable: t("本机 Core 的诊断日志暂不可用",
    "Local Core diagnostics are temporarily unavailable"),
  instance_changed: t("Core 实例已变化，请重试日志连接",
    "The Core instance changed. Retry the log connection"),
  identity_mismatch: t("无法核实日志专线身份", "Couldn’t verify the log connection’s identity"),
  slow_consumer: t("窗口接收积压，重试可补读", "The window is behind. Retry to catch up"),
  cursor_ahead: t("上次读取位置已超出日志范围，请从最新页重新开始",
    "The last position is outside the log range. Start from the latest page"),
};

function message(view: Readonly<DiagnosticsView>) {
  switch (view.phase) {
    case "waiting": return t("等待工作台重新连接…", "Waiting for the workspace to reconnect…");
    case "opening": return t("正在连接日志专线…", "Connecting to the log stream…");
    case "recovering": return t("正在补读断线期间的日志…", "Catching up on logs missed while disconnected…");
    case "live": return view.paging ? t("正在翻页…", "Loading page…")
      : view.newer ? t("正在浏览历史 · 实时接收中", "Browsing history · Receiving live logs") : t("实时接收中", "Receiving live logs");
    case "failed": {
      const code = view.error!;
      const issue = problems[code] ?? t("日志专线中断", "Log stream interrupted");
      return locale === "zh-CN" ? `${issue}（${code}）` : `${issue} (${code})`;
    }
  }
}

function rowKey(row: DiagnosticsRow) {
  return "seq" in row ? row.seq : `${row.code}:${row.from_seq}:${row.to_seq}`;
}

function logRow(row: DiagnosticsRow) {
  if ("code" in row) {
    const reason = row.code === "cursor_expired" ? t("历史已淘汰", "History expired") : t("实时缺口 · 接收滞后", "Gap in live logs · Receiver lag");
    return element("p", (locale === "zh-CN"
      ? `${reason}，无法核实全局序号 [${row.from_seq}, ${row.to_seq}]`
      : `${reason}. Can’t verify global sequence numbers [${row.from_seq}, ${row.to_seq}]`), "log-gap");
  }
  const item = element("details");
  const summary = element("summary");
  const time = element("time", logTime.format(new Date(row.at)));
  time.dateTime = time.title = row.at;
  const level = element("strong", row.level);
  level.dataset.level = row.level;
  const duration = row.duration_ms === undefined ? "" : `${row.duration_ms.toLocaleString(locale)} ms`;
  summary.append(element("span", "#" + row.seq), time, level,
    element("span", `${row.component}/${row.operation}`), element("span", row.result), element("span", duration));

  const fields = element("dl", "", "fields");
  const values = [["#", row.seq], [t("级别", "Level"), row.level], [t("组件", "Component"), row.component],
    [t("操作", "Operation"), row.operation], [t("结果", "Result"), row.result]];
  function field(label: string, value?: string | number) {
    if (value === undefined) return;
    values.push([label, String(value)]);
    fields.append(element("dt", label), element("dd", String(value)));
  }
  field(t("UTC 时间", "Time (UTC)"), row.at);
  field(t("诊断关联号", "Diagnostic ID"), row.correlation_id);
  field(t("Core 实例", "Core instance"), row.instance_id);
  field(t("树 ID", "Tree ID"), row.tree_id);
  field(t("轮次 ID", "Turn ID"), row.run_id);
  field(t("任务 ID", "Task ID"), row.task_id);
  field(t("提供方（仅同代可关联）", "Provider (same Core instance only)"), row.provider_id);
  field(t("后端", "Backend"), row.attrs?.driver);
  if (row.attrs?.http_status !== row.failure?.http_status) field(t("HTTP 状态", "HTTP status"), row.attrs?.http_status);
  field(t("数量", "Count"), row.attrs?.count?.toLocaleString(locale));
  field(t("回收范围", "Reclaim scope"), row.attrs?.reclaim_scope);
  item.append(summary, fields);
  if (row.failure) {
    const info = failureInfo(row.failure);
    const cause = element("span", "", "log-failure");
    cause.append(element("strong", info.label, "failure-origin"), " ", info.summary, " · ",
      element("code", row.failure.category + "/" + row.failure.code), " · ", element("code", row.failure.stage));
    summary.append(cause);
    item.append(failureFields(row.failure));
  }
  bindContextMenu(item, () => {
    const summary = [...values, ...(row.failure ? receipt(row.failure) : [])].map(([key, value]) => key + " = " + value).join("\n");
    return { items: [disclosureItem(item), copyItem(t("复制诊断回执", "Copy diagnostic receipt"), summary)] };
  });
  return item;
}

// Both lists are ordered. Only insert new rows and remove evicted ones so
// retained text nodes, open disclosures and keyboard focus stay in place.
function updateRows(list: HTMLElement, rows: readonly DiagnosticsRow[]) {
  const keys = new Set(rows.map(rowKey));
  for (const node of Array.from(list.children)) {
    if (!keys.has(node.getAttribute("data-row")!)) node.remove();
  }
  let next = list.firstElementChild;
  for (const row of rows) {
    const key = rowKey(row);
    if (next && next.getAttribute("data-row") === key) {
      next = next.nextElementSibling;
    } else {
      const node = logRow(row);
      node.dataset.row = key;
      list.insertBefore(node, next);
    }
  }
}

function choices(values: readonly string[]) {
  const select = element("select");
  select.add(new Option(t("全部", "All"), ""));
  for (const value of values) select.add(new Option(value, value));
  return select;
}

function label(text: string, control: HTMLElement) {
  const field = element("label", text);
  field.append(control);
  return field;
}

export function createDiagnostics(session: ThreadSession) {
  const details = document.getElementById("details")!;
  const reconnect = document.getElementById("retry")!;
  const trigger = element("button", t("诊断日志", "Diagnostics"), "quiet log-open");
  trigger.title = t("打开时单独协商 diagnostics 能力",
    "Negotiates diagnostics separately when opened");
  trigger.setAttribute("aria-haspopup", "dialog");
  details.querySelector("h2")!.after(trigger);

  const panel = element("section");
  panel.hidden = true;
  panel.id = "diagnostics-panel";
  panel.setAttribute("aria-label", t("诊断日志", "Diagnostics"));
  trigger.setAttribute("aria-controls", "settings-panel");
  const header = element("header", "", "line");
  const scope = element("span");
  header.append(scope);

  const form = element("form");
  form.autocomplete = "off";
  const level = choices(logLevels);
  const component = choices(logComponents);
  const advanced = element("details");
  const tree = element("input");
  tree.placeholder = t("可选，32 位小写十六进制", "Optional, 32 lowercase hex digits");
  tree.spellcheck = false;
  tree.oninvalid = () => { advanced.open = true; };
  advanced.append(element("summary", t("高级筛选", "Advanced filters")), label(t("树 ID", "Tree ID"), tree));
  let logs: Readonly<DiagnosticsView> | undefined;
  let project = "";
  function syncProject() {
    if (project === session.workspace) return false;
    project = session.workspace;
    tree.value = "";
    tree.setCustomValidity("");
    return true;
  }
  function knownTrees() {
    const items = new Map<string, ChoiceItem>();
    const { sessions, root, selectedTree, connection } = session;
    if (connection.status !== "connected" || panel.hidden || project !== session.workspace) return [];
    function add(value: string, label: string) {
      if (!items.has(value) && !session.isRemoved(value)) items.set(value, { value, label, detail: value });
    }
    if (root && root.tree_id === selectedTree) {
      const row = sessions?.items.get(selectedTree);
      add(selectedTree, [t("当前会话", "Current conversation"), row && "title" in row && row.title].filter(Boolean).join(" · "));
    }
    if (sessions && (sessions.recent ? session.hasRecent : session.hasIndex)) {
      for (const [id, row] of sessions.items) {
        add(id, ("title" in row && row.title) || t("当前项目已加载会话", "Loaded conversation in current project"));
      }
    }
    if (logs?.phase === "live") {
      for (const row of [...logs.history, ...logs.tail].reverse()) {
        if ("seq" in row && row.tree_id) add(row.tree_id, t("已加载日志 · 所有项目", "Loaded logs · All projects"));
      }
    }
    return Array.from(items.values());
  }
  const known = createChoice({
    label: t("选择会话", "Choose conversation"), value: () => tree.value, items: knownTrees,
    current: () => !panel.hidden && session.connection.status === "connected" && project === session.workspace,
    onPick(id) {
      tree.value = id;
      tree.setCustomValidity("");
      form.requestSubmit();
    },
  });
  known.menu.addEventListener("beforetoggle", event => {
    if (event.newState === "open") syncProject();
  }, true);
  const treeField = element("div", "", "log-tree");
  treeField.append(known.root, advanced);
  const apply = element("button", t("应用筛选", "Apply filters"), "primary");
  const clear = element("button", t("清除筛选", "Clear filters"), "quiet");
  clear.type = "button";
  form.append(label(t("级别", "Level"), level), label(t("组件", "Component"), component), treeField, apply, clear);

  const tools = element("div", "", "line log-tools");
  const status = element("span");
  status.setAttribute("role", "status");
  const retry = element("button", t("重试", "Retry"), "log-retry");
  const older = element("button", t("较早", "Older"), "quiet log-older");
  const newer = element("button", t("较新", "Newer"), "quiet");
  const latest = element("button", t("回到实时", "Back to live"), "quiet log-latest");
  tools.append(status, retry, older, newer, latest);

  const viewport = element("div", "", "log-scroll");
  viewport.tabIndex = 0;
  viewport.setAttribute("role", "region");
  viewport.setAttribute("aria-label", t("诊断记录，展开可查看详情", "Log entries. Expand for details."));
  const empty = element("p", "", "log-empty");
  const history = element("div");
  const boundary = element("p", "", "log-boundary");
  const tail = element("div");
  viewport.append(empty, history, boundary, tail);
  const footer = element("footer", "", "line");
  const snapshot = element("span");
  const dropped = element("span");
  const truncated = element("span", t(`本窗口仅保留最新 ${tailLimit} 条实时记录`,
    `Only the latest ${tailLimit} live entries are kept in this window`), "log-warning");
  footer.append(snapshot, dropped, truncated);
  panel.append(header, form, tools, viewport, footer);
  document.getElementById("settings-content")!.append(panel);

  const stream = new DiagnosticsStream(render);

  function controls(view: Readonly<DiagnosticsView>) {
    const text = message(view);
    if (status.textContent !== text) status.textContent = text;
    status.classList.toggle("log-warning", view.phase === "failed");
    const waiting = view.phase === "waiting";
    const restart = view.error === "cursor_ahead";
    retry.hidden = waiting ? reconnect.hidden : view.phase !== "failed";
    if (retry.hidden) retry.onclick = null;
    else {
      const { filter } = view;
      retry.textContent = waiting ? t("重新连接", "Reconnect") : restart ? t("从最新页开始", "Start from latest page") : t("重试", "Retry");
      retry.onclick = () => {
        if (waiting) reconnect.click();
        else if (restart) stream.open(filter);
        else stream.retry();
      };
    }
    const busy = view.phase !== "live" || view.paging;
    older.ariaDisabled = String(busy || !view.older);
    newer.ariaDisabled = String(busy || !view.newer);
    latest.ariaDisabled = String(busy);
    apply.ariaDisabled = clear.ariaDisabled = String(waiting);
    const page = view.snapshot;
    snapshot.textContent = page ? (locale === "zh-CN"
      ? `上次查询截至 #${page.head_seq} · ${page.floor_seq === "0" ? "尚无淘汰" : "已淘汰至 #" + page.floor_seq}`
      : `Last query through #${page.head_seq} · ${page.floor_seq === "0" ? "Nothing expired" : "Expired through #" + page.floor_seq}`) : "";
    dropped.textContent = page ? (locale === "zh-CN"
      ? `本代入口累计丢弃 ${page.ingress_dropped.toLocaleString(locale)} 条（不占序号）`
      : `Dropped on intake since Core started · ${page.ingress_dropped.toLocaleString(locale)} (no sequence numbers assigned)`) : "";
    dropped.classList.toggle("log-warning", !!page?.ingress_dropped);
  }

  function atBottom() {
    return viewport.scrollHeight - viewport.clientHeight - viewport.scrollTop <= 1;
  }

  // The first visible row may itself be evicted by a page or a catch-up batch.
  function visibleRows() {
    const top = viewport.getBoundingClientRect().top + viewport.clientTop;
    const bottom = top + viewport.clientHeight;
    const visible = [];
    for (const node of Array.from(viewport.querySelectorAll<HTMLElement>("[data-row]"))) {
      const rect = node.getBoundingClientRect();
      if (rect.top >= bottom) break;
      if (rect.bottom > top) visible.push({ node, offset: rect.top - top });
    }
    return visible;
  }

  function reading() {
    const selection = window.getSelection();
    return {
      anchor: visibleRows()[0]?.node ?? null,
      bottom: atBottom(),
      focus: document.activeElement,
      range: selection && !selection.isCollapsed ? selection.getRangeAt(0).cloneRange() : null,
    };
  }

  function page(direction: "older" | "newer") {
    const requested = reading();
    void stream.page(direction, (evicted, hideTail) => {
      const current = reading();
      // Live appends can move the first visible row while following the bottom.
      const moved = current.anchor !== requested.anchor && !(requested.bottom && current.bottom);
      const { range } = current;
      const sameSelection = range && requested.range
        && range.compareBoundaryPoints(Range.START_TO_START, requested.range) === 0
        && range.compareBoundaryPoints(Range.END_TO_END, requested.range) === 0;
      function affected(node: Element) {
        return (moved && node.contains(current.anchor))
          || (current.focus !== requested.focus && node.contains(current.focus))
          || (!sameSelection && range?.intersectsNode(node));
      }
      if (hideTail && (affected(boundary) || affected(tail))) return true;
      const keys = new Set(evicted.map(rowKey));
      return Array.from(history.children).some(node => keys.has(node.getAttribute("data-row")!) && affected(node));
    });
  }

  function render(view: Readonly<DiagnosticsView>, change: DiagnosticsChange) {
    logs = view;
    const focus = document.activeElement;
    const follow = change === "latest" || (change === "tail" && !view.newer && !contextMenuInside(viewport) && atBottom());
    const shifting = change === "older" || change === "newer"
      || (change === "tail" && !follow && !view.newer && view.truncated);
    const visible = shifting ? visibleRows() : [];

    if (change === "reset") {
      const { level, component, tree_id } = view.filter;
      const filters = [level, component, tree_id].filter(Boolean).join(" · ");
      scope.textContent = (locale === "zh-CN"
        ? `只读 · UTC · ${filters || "所有项目"}`
        : `Read-only · UTC · ${filters || "All projects"}`);
    }
    if (change !== "tail" || view.phase === "recovering") controls(view);
    if (change !== "status" && change !== "tail") {
      updateRows(history, view.history);
      empty.hidden = view.historyHead === null || !!view.history.length;
      if (!empty.hidden) empty.textContent = view.older || view.newer
        ? t("当前历史无匹配记录，可继续翻页", "No matches on this page. You can keep browsing.")
        : t("暂无匹配的历史记录", "No matching history");
      if (change === "latest") boundary.textContent = (locale === "zh-CN"
        ? `历史截至 #${view.historyHead} · 以下为实时与补读记录`
        : `History through #${view.historyHead} · Live and recovered entries follow`);
    }
    if (change === "reset" || change === "tail") updateRows(tail, view.tail);
    tail.hidden = view.newer;
    boundary.hidden = view.newer || !view.tail.length;
    truncated.hidden = !view.truncated;

    if (focus && (!focus.isConnected || (focus === retry && retry.hidden) || (tail.hidden && tail.contains(focus)))) {
      viewport.focus({ preventScroll: true });
    }
    const anchor = visible.find(({ node }) => node.isConnected && !node.closest("[hidden]"));
    if (follow) viewport.scrollTop = viewport.scrollHeight;
    else if (anchor) {
      const top = viewport.getBoundingClientRect().top + viewport.clientTop;
      viewport.scrollTop += anchor.node.getBoundingClientRect().top - top - anchor.offset;
    } else if (change === "older") viewport.scrollTop = viewport.scrollHeight;
    else if (change === "newer") viewport.scrollTop = 0;
  }

  function open() {
    syncProject();
    panel.hidden = false;
    stream.open();
    level.focus();
  }
  function dismiss() {
    known.close();
    logs = undefined;
    stream.close();
    panel.hidden = true;
    history.replaceChildren();
    tail.replaceChildren();
    retry.onclick = null;
    form.reset();
    advanced.open = false;
    tree.setCustomValidity("");
    known.refresh();
  }
  tree.oninput = () => tree.setCustomValidity("");
  form.onsubmit = event => {
    event.preventDefault();
    if (apply.ariaDisabled === "true") return;
    if (syncProject()) {
      known.refresh();
      known.focus();
      return;
    }
    if (!stream.open({ level: level.value, component: component.value, tree_id: tree.value })) {
      advanced.open = true;
      tree.setCustomValidity(t("请输入 32 位小写十六进制树 ID，或留空。",
        "Enter a 32-digit lowercase hexadecimal tree ID or leave blank."));
      tree.reportValidity();
    } else known.refresh();
  };
  clear.onclick = () => {
    if (clear.ariaDisabled === "true") return;
    syncProject();
    form.reset();
    advanced.open = false;
    tree.setCustomValidity("");
    known.refresh();
    stream.open();
  };
  older.onclick = () => page("older");
  newer.onclick = () => page("newer");
  latest.onclick = () => void stream.page("latest");
  viewport.onkeydown = event => {
    if (event.key === "PageUp" && viewport.scrollTop <= 1 && older.ariaDisabled === "false") {
      event.preventDefault();
      older.click();
    } else if (event.key === "PageDown" && atBottom() && newer.ariaDisabled === "false") {
      event.preventDefault();
      newer.click();
    }
  };
  return {
    trigger, open, dismiss,
    connectionChanged(state: ConnectionState) {
      known.close();
      logs = undefined;
      known.trigger.disabled = state.status !== "connected";
      stream.connectionChanged(state);
    },
  };
}
