import { DiagnosticsStream, logComponents, logLevels } from "./diagnostics-stream";
import type { DiagnosticsChange, DiagnosticsRow, DiagnosticsView } from "./diagnostics-stream";
import { element } from "./turn";
import type { ConnectionState, LogsError } from "./types";
import "./diagnostics.css";

const problems: Partial<Record<LogsError["code"], string>> = {
  version_mismatch: "日志专线需要 IPC 1.7",
  unsupported_command: "本机 Core 未授予 diagnostics_logs 能力",
  diagnostics_unavailable: "本机 Core 的诊断日志暂不可用",
  instance_changed: "Core 实例已变化，请重试日志连接",
  identity_mismatch: "无法核实日志专线身份",
  slow_consumer: "窗口接收积压，重试可补读",
  cursor_ahead: "上次读取位置已超出日志范围，请从最新页重新开始",
};

function message(view: Readonly<DiagnosticsView>) {
  switch (view.phase) {
    case "waiting": return "等待工作台重新连接…";
    case "opening": return "正在连接日志专线…";
    case "recovering": return "正在补读断线期间的日志…";
    case "live": return view.paging ? "正在翻页…" : view.newer ? "正在浏览历史 · 实时接收中" : "实时接收中";
    case "failed": {
      const code = view.error!;
      return `${problems[code] ?? "日志专线中断"}（${code}）`;
    }
  }
}

function rowKey(row: DiagnosticsRow) {
  return "seq" in row ? row.seq : `${row.code}:${row.from_seq}:${row.to_seq}`;
}

function logRow(row: DiagnosticsRow) {
  if ("code" in row) {
    const reason = row.code === "cursor_expired" ? "历史已淘汰" : "实时缺口 · 接收滞后";
    return element("p", `${reason}，无法核实全局序号 [${row.from_seq}, ${row.to_seq}]`, "log-gap");
  }
  const item = element("details");
  const summary = element("summary");
  const time = element("time", row.at.slice(5, 19).replace("T", " "));
  time.dateTime = time.title = row.at;
  const level = element("strong", row.level);
  level.dataset.level = row.level;
  const duration = row.duration_ms === undefined ? "" : `${row.duration_ms} ms`;
  summary.append(element("span", "#" + row.seq), time, level,
    element("span", `${row.component}/${row.operation}`), element("span", row.result), element("span", duration));

  const fields = element("dl", "", "fields");
  function field(label: string, value?: string | number) {
    if (value !== undefined) fields.append(element("dt", label), element("dd", String(value)));
  }
  field("UTC 时间", row.at);
  field("Core 实例", row.instance_id);
  field("树 ID", row.tree_id);
  field("轮次 ID", row.run_id);
  field("任务 ID", row.task_id);
  field("提供方（仅同代可关联）", row.provider_id);
  field("后端", row.attrs?.driver);
  field("HTTP 状态", row.attrs?.http_status);
  field("数量", row.attrs?.count);
  field("回收范围", row.attrs?.reclaim_scope);
  item.append(summary, fields);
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
  select.add(new Option("全部", ""));
  for (const value of values) select.add(new Option(value, value));
  return select;
}

function label(text: string, control: HTMLElement) {
  const field = element("label", text);
  field.append(control);
  return field;
}

export function createDiagnostics() {
  const details = document.getElementById("details")!;
  const connection = document.querySelector<HTMLButtonElement>("#connection")!;
  const reconnect = document.getElementById("retry")!;
  const trigger = element("button", "诊断日志", "quiet log-open");
  trigger.title = "打开时单独协商 diagnostics_logs 能力";
  trigger.setAttribute("aria-haspopup", "dialog");
  details.querySelector("h2")!.after(trigger);

  const panel = element("dialog");
  panel.id = "diagnostics-panel";
  panel.setAttribute("aria-label", "诊断日志");
  trigger.setAttribute("aria-controls", panel.id);
  const header = element("header", "", "line");
  const close = element("button", "关闭", "quiet");
  const scope = element("span");
  header.append(element("h2", "诊断日志"), scope, close);

  const form = element("form");
  form.autocomplete = "off";
  const level = choices(logLevels);
  level.autofocus = true;
  const component = choices(logComponents);
  const tree = element("input");
  tree.placeholder = "可选，32 位小写十六进制";
  tree.spellcheck = false;
  const apply = element("button", "应用筛选", "primary");
  const clear = element("button", "清除筛选", "quiet");
  clear.type = "button";
  form.append(label("级别", level), label("组件", component), label("树 ID", tree), apply, clear);

  const tools = element("div", "", "line log-tools");
  const status = element("span");
  status.setAttribute("role", "status");
  const retry = element("button", "重试");
  const older = element("button", "较早", "quiet log-older");
  const newer = element("button", "较新", "quiet");
  const latest = element("button", "回到实时", "quiet");
  tools.append(status, retry, older, newer, latest);

  const viewport = element("div", "", "log-scroll");
  viewport.tabIndex = 0;
  viewport.setAttribute("role", "region");
  viewport.setAttribute("aria-label", "诊断记录，展开可查看详情");
  const empty = element("p", "", "log-empty");
  const history = element("div");
  const boundary = element("p", "", "log-boundary");
  const tail = element("div");
  viewport.append(empty, history, boundary, tail);
  const footer = element("footer", "", "line");
  const snapshot = element("span");
  const dropped = element("span");
  const truncated = element("span", "本窗口仅保留最新 256 条实时记录", "log-warning");
  footer.append(snapshot, dropped, truncated);
  panel.append(header, form, tools, viewport, footer);
  document.body.append(panel);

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
      retry.textContent = waiting ? "重新连接" : restart ? "从最新页开始" : "重试";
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
    snapshot.textContent = page ? `上次查询截至 #${page.head_seq} · ${page.floor_seq === "0" ? "尚无淘汰" : "已淘汰至 #" + page.floor_seq}` : "";
    dropped.textContent = page ? `本代入口累计丢弃 ${page.ingress_dropped} 条（不占序号）` : "";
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
    const focus = document.activeElement;
    const follow = change === "latest" || (change === "tail" && !view.newer && atBottom());
    const shifting = change === "older" || change === "newer"
      || (change === "tail" && !follow && !view.newer && view.truncated);
    const visible = shifting ? visibleRows() : [];

    if (change === "reset") {
      const { level, component, tree_id } = view.filter;
      const filters = [level, component, tree_id].filter(Boolean).join(" · ");
      scope.textContent = `只读 · UTC · ${filters || "所有项目"}`;
    }
    if (change !== "tail" || view.phase === "recovering") controls(view);
    if (change !== "status" && change !== "tail") {
      updateRows(history, view.history);
      empty.hidden = view.historyHead === null || !!view.history.length;
      if (!empty.hidden) empty.textContent = view.older || view.newer ? "当前历史无匹配记录，可继续翻页" : "暂无匹配的历史记录";
      if (change === "latest") boundary.textContent = `历史截至 #${view.historyHead} · 以下为实时与补读记录`;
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

  trigger.onclick = () => {
    panel.showModal();
    stream.open();
  };
  let returning = false;
  function dismiss() {
    stream.close();
    panel.close();
    history.replaceChildren();
    tail.replaceChildren();
    retry.onclick = null;
    form.reset();
    tree.setCustomValidity("");
    // Both toolbar buttons are unavailable during a main connection attempt.
    returning = connection.disabled && reconnect.hidden;
    const target = details.matches(":popover-open") ? trigger : reconnect.hidden ? connection : reconnect;
    target.focus();
  }
  close.onclick = dismiss;
  panel.oncancel = event => {
    event.preventDefault();
    dismiss();
  };
  tree.oninput = () => tree.setCustomValidity("");
  form.onsubmit = event => {
    event.preventDefault();
    if (apply.ariaDisabled === "true") return;
    if (!stream.open({ level: level.value, component: component.value, tree_id: tree.value })) {
      tree.setCustomValidity("请输入 32 位小写十六进制树 ID，或留空。");
      tree.reportValidity();
    }
  };
  clear.onclick = () => {
    if (clear.ariaDisabled === "true") return;
    form.reset();
    tree.setCustomValidity("");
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
    connectionChanged(state: ConnectionState) {
      stream.connectionChanged(state);
      if (state.status === "closed" && panel.open) dismiss();
      if (returning && state.status !== "connecting") {
        returning = false;
        if (document.activeElement === document.body) (reconnect.hidden ? connection : reconnect).focus();
      }
    },
  };
}
