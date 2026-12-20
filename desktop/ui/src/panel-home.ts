import { locale, t } from "./i18n";
import { layers } from "./profiles";
import type { ThreadSession } from "./session";
import { iconButton, iconReason, starIcon } from "./star-icons";
import { element } from "./turn";
import type { Capability, ProfileScope } from "./types";

type Icon = Parameters<typeof starIcon>[0];

export function available(session: ThreadSession, ...names: Capability[]) {
  const { connection } = session;
  return connection.status === "connected" && names.every(name => connection.negotiated.capabilities.includes(name));
}

export function action(name: Icon, label: string, click: () => void, style = "") {
  const button = element("button", "", style);
  if (name === "refresh" && style === "quiet") iconButton(button, name, label);
  else button.append(starIcon(name), element("span", label));
  button.onclick = event => { if (event.detail <= 1) click(); };
  return button;
}

export function metric(label: string, value: string, detail = "") {
  const cell = element("div");
  cell.append(element("dt", label), element("dd", value));
  if (detail) cell.append(element("dd", detail, "metric-note"));
  return cell;
}

export function panelHome(session: ThreadSession, kind: "profile" | "workflow",
  manage: ((scope?: ProfileScope) => void) | { mine(): void; presets(): void; enabled: HTMLElement }, reload: () => void, filter: () => void) {
  const roles = typeof manage === "function";
  const panel = document.getElementById(kind + "-home")!;
  const container = element("div", "", "overview");
  const header = element("div", "", "overview-heading");
  const copy = element("div");
  const title = element("h2", roles ? t("角色用量", "Role usage") : t("执行概览", "Workflow runs"));
  title.id = roles ? "usage-title" : "runs-title";
  title.tabIndex = -1;
  const subtitle = element("p");
  copy.append(title);
  if (roles) copy.append(subtitle);
  const catalog = roles ? action("star", t("角色管理", "Manage roles"), () => manage())
    : action("workflow", t("模板管理", "Manage templates"), manage.mine);
  const refresh = action("refresh", t("刷新", "Refresh"), () => { if (refresh.ariaDisabled !== "true") reload(); }, "quiet");
  const create = roles ? action("plus", t("新建角色与预设", "New role or preset"), () => choose(scope.hidden), "primary")
    : action("star", t("使用预设", "Use preset"), manage.presets, "primary");
  const scope = element("div", "", "scope-choice line");
  scope.hidden = true;
  if (roles) {
    scope.id = "profile-choice";
    scope.append(element("span", t("选择保存位置", "Choose a scope")));
    for (const layer of ["global", "workspace", "project"] as const) {
      const option = element("button", layers[layer]);
      option.value = layer;
      option.onclick = event => {
        if (event.detail > 1 || scope.hidden) return;
        choose(false);
        manage(layer);
      };
      scope.append(option);
    }
    create.setAttribute("aria-controls", scope.id);
    create.setAttribute("aria-expanded", "false");
  }
  function choose(open: boolean) {
    scope.hidden = !open;
    create.setAttribute("aria-expanded", String(open));
    if (open) scope.querySelector("button")!.focus();
    else create.focus();
  }
  panel.onkeydown = event => {
    if (event.isComposing || event.keyCode === 229) return;
    if (event.key === "Enter" && event.repeat && event.target instanceof HTMLButtonElement) event.preventDefault();
    if (event.key === "Escape" && !scope.hidden) {
      event.preventDefault();
      choose(false);
    }
  };
  for (const button of [create, catalog]) {
    if (button === catalog || !roles) {
      button.setAttribute("aria-haspopup", "dialog");
      button.setAttribute("aria-controls", "catalog");
    }
    button.title = button.textContent!;
  }
  header.append(copy, refresh, catalog, create);
  const notice = element("p", "", "overview-notice");
  notice.setAttribute("role", "status");
  const stats = element("dl", "", "metrics");
  const filters = element("div", "", "overview-filters");
  const tabs = element("div", "", "line");
  const search = element("input");
  search.type = "search";
  search.placeholder = roles ? t("搜索角色或项目", "Search roles or projects") : t("搜索工作流、步骤或树 ID", "Search workflows, steps or tree IDs");
  search.setAttribute("aria-label", search.placeholder);
  search.oninput = filter;
  let selected = 0;
  const labels = [t("全部", "All"), ...(roles ? [t("恒星", "Stars"), t("行星", "Planets")]
    : [t("等你处理", "Needs you"), t("进行中", "In progress"), t("已结束", "Ended")])];
  const buttons = labels.map((label, index) => {
    const button = element("button", label, "quiet");
    button.setAttribute("aria-pressed", String(!index));
    button.onclick = () => {
      buttons[selected].setAttribute("aria-pressed", "false");
      selected = index;
      button.setAttribute("aria-pressed", "true");
      filter();
    };
    return button;
  });
  tabs.append(...buttons);
  filters.append(tabs, search);
  const results = element("div", "", roles ? "usage-list" : "run-list");
  container.append(header);
  if (roles) container.append(scope);
  else container.append(manage.enabled, element("h3", t("执行记录", "Run history")));
  container.append(notice, stats, filters, results);
  panel.append(container);

  function status(text: string, busy = false) {
    notice.textContent = text;
    notice.hidden = !text;
    notice.classList.toggle("loading", busy);
    refresh.ariaDisabled = String(roles && busy);
    refresh.disabled = session.connection.status !== "connected";
    iconReason(refresh, refresh.disabled ? t("请重新连接", "Reconnect first") : roles && busy ? t("正在刷新…", "Refreshing…") : "");
    results.setAttribute("aria-busy", String(busy));
    const entry = document.querySelector<HTMLButtonElement>(roles ? "#manage-profiles" : "#manage-workflows")!;
    catalog.disabled = entry.disabled;
    catalog.title = entry.title;
    if (roles) {
      create.hidden = !session.allows("profile_save");
      scope.querySelectorAll("button").forEach(option => { option.disabled = !session.workspace && option.value !== "global"; });
      if (create.hidden) {
        scope.hidden = true;
        create.setAttribute("aria-expanded", "false");
      }
    }
    subtitle.textContent = t("本机 · 所有项目累计", "This device · All projects · All time");
    subtitle.title = subtitle.textContent;
  }
  function show(rows: HTMLElement[], metrics: HTMLElement[], hasData: boolean, emptyText = "", next?: HTMLButtonElement) {
    const active = document.activeElement;
    const focus = active instanceof HTMLElement && results.contains(active) ? active.dataset.key : undefined;
    if (!hasData && session.connection.status === "disconnected") {
      emptyText = roles ? t("连接本机 Core 后查看角色用量。", "Connect to the local Core to view role usage.")
        : t("连接本机 Core 后查看执行记录。", "Connect to the local Core to view runs.");
      next = action("refresh", t("重新连接", "Reconnect"), () => document.getElementById("retry")!.click());
    }
    filters.hidden = !hasData;
    stats.hidden = !metrics.length;
    stats.replaceChildren(...metrics);
    results.replaceChildren(...rows);
    if (!rows.length && (hasData || emptyText)) {
      const empty = element("div", "", "overview-empty");
      const icon = starIcon(roles ? "planet" : "workflow");
      empty.append(icon, element("p", hasData ? t("没有匹配的记录", "No matching results") : emptyText));
      if (hasData) {
        const reset = element("button", t("清除筛选", "Clear filters"));
        reset.onclick = () => { search.value = ""; buttons[0].click(); search.focus(); };
        empty.append(reset);
      } else if (next) empty.append(next);
      results.append(empty);
    }
    if (focus) {
      const replacement = rows.find(row => row.dataset.key === focus && row instanceof HTMLButtonElement && !row.disabled);
      (replacement ?? title).focus({ preventScroll: true });
    } else if (active && !active.isConnected) title.focus({ preventScroll: true });
  }
  function hide() {
    panel.hidden = scope.hidden = true;
    if (roles) create.setAttribute("aria-expanded", "false");
  }
  return { panel, title, status, show, hide, get selected() { return selected; },
    get query() { return search.value.trim().toLocaleLowerCase(locale); } };
}
