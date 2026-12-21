import { list_workspaces, profile_usage } from "./bridge";
import { compareBusinessIds } from "./business-id";
import { locale, t } from "./i18n";
import { projectName, shortId } from "./navigation";
import { action, available, metric, panelHome } from "./panel-home";
import { createProfileReader, layers } from "./profiles";
import type { ThreadSession } from "./session";
import { starIcon } from "./star-icons";
import { element } from "./turn";
import type { ProfileKind, ProfileScope, ProfileSummary, ProfileUsage } from "./types";
import { meter, percent, visualHint } from "./usage-display";

type Identity = Pick<ProfileUsage, "kind" | "scope" | "profile_id" | "workspace_key">;
type Configured = { summary: ProfileSummary; kind: ProfileKind };
interface Counts { calls: bigint; reported: bigint; tokens: bigint }
interface Role extends Identity {
  counts?: Counts;
  summary?: ProfileSummary;
  path?: string;
}

const names = { star: t("恒星", "Star"), planet: t("行星", "Planet") };
const zero = (): Counts => ({ calls: 0n, reported: 0n, tokens: 0n });
const number = (value: bigint) => value.toLocaleString(locale);

function key({ kind, scope, profile_id, workspace_key }: Identity) {
  return JSON.stringify([kind, scope, profile_id, scope === "global" ? "" : workspace_key]);
}

// The path input accepts either Windows separator. Do not case-fold
// directory names or guess whether different aliases share an identity.
function directoryPath(path: string) {
  return path.replaceAll("/", "\\").replace(/\\+$/, "");
}

function accumulate(target: Counts, row: ProfileUsage) {
  target.calls += BigInt(row.calls);
  target.reported += BigInt(row.reported_calls);
  if (row.total_tokens !== undefined) target.tokens += BigInt(row.total_tokens);
}

async function readUsage(current: () => boolean) {
  const roles = new Map<string, Role>();
  const total = zero();
  let after_id = "";
  let partial = false;
  try {
    for (;;) {
      const page = await profile_usage({ params: after_id ? { after_id } : {} });
      if (!current()) return;
      for (const row of page.usage) {
        const id = key(row);
        const counts = roles.get(id)?.counts ?? zero();
        accumulate(counts, row);
        accumulate(total, row);
        roles.set(id, { ...row, counts });
      }
      partial ||= page.partial;
      if (!page.next_after_id) return { roles, total, partial };
      if (page.next_after_id <= after_id) throw new Error();
      after_id = page.next_after_id;
    }
  } catch {
    // A transport failure is not a complete scan with a few unreadable trees.
    return;
  }
}

export async function readProjects(session: ThreadSession, current: () => boolean) {
  const paths = new Map<string, string>();
  if (!session.hasIndex) return paths;
  let after_key = "";
  try {
    for (;;) {
      const page = await list_workspaces({ params: after_key ? { after_key } : {} });
      if (!current()) break;
      for (const item of page.workspaces) paths.set(item.workspace_key, item.workspace);
      if (!page.truncated) break;
      if (page.next_after_key <= after_key) throw new Error();
      after_key = page.next_after_key;
    }
  } catch {
    // Paths are optional labels. Unresolved keys stay separate and read-only.
  }
  return paths;
}

async function configuredRoles(session: ThreadSession, current: () => boolean) {
  const reader = createProfileReader(session, current);
  const configured: Configured[] = [];
  let incomplete = false;
  // Physical summaries include active overrides in lower scopes. Opening
  // the dashboard must never fetch a role's prompt or infer its kind.
  const scopes: ProfileScope[] = session.workspace ? ["global", "workspace", "project"] : ["global"];
  for (const scope of scopes) {
    let after = "";
    try {
      while (reader.current()) {
        const page = await reader.list(scope, after || undefined);
        for (const summary of page.profiles) {
          if (summary.state !== "active") continue;
          if (summary.kind && summary.scope === scope) configured.push({ summary, kind: summary.kind });
          else incomplete = true;
        }
        if (!page.truncated) break;
        if (compareBusinessIds(page.next_after_id, after) <= 0) throw new Error();
        after = page.next_after_id;
      }
    } catch {
      incomplete = true;
    }
  }
  return { configured, incomplete };
}

function tokens(counts?: Counts) {
  return counts?.reported ? number(counts.tokens) : "—";
}

function coverage(counts: Counts) {
  return t("覆盖 ", "Coverage ") + number(counts.reported) + " / " + number(counts.calls) + t(" 次执行", " executions");
}

export function createProfileUsage(session: ThreadSession, manage: (target?: ProfileScope | ProfileSummary) => void) {
  const home = panelHome(session, "profile", manage, reload, render);
  let epoch = 0;
  let workspace = "";
  let roles: Role[] = [];
  let total: Counts | undefined;
  let warnings: string[] = [];
  let busy = false;

  function roleRow(role: Role) {
    const { summary, counts, scope, kind, profile_id, workspace_key, path } = role;
    const canOpen = summary && available(session, "profiles");
    const row = canOpen ? element("button") : element("div");
    row.className = "usage-row";
    row.dataset.key = key(role);
    const identity = element("span", "", "role-identity");
    const name = element("strong", summary?.display_name || profile_id);
    const info = element("span", "", "role-label");
    const source = element("span", names[kind] + " · " + layers[scope]);
    if (scope !== "global") {
      if (path) source.append(" · ", element("bdi", projectName(path)));
      if (!summary && workspace_key) source.append(" · ", shortId(workspace_key));
    }
    if (summary?.shadowed_by) source.append(t(" · 被覆盖", " · Overridden"));
    if (!summary) source.append(path && directoryPath(path) !== directoryPath(workspace)
      ? t(" · 其他项目 · 只读", " · Other project · Read-only") : t(" · 仅统计", " · Usage only"));
    info.append(name, source);
    if (summary && summary.display_name !== profile_id) info.append(element("code", profile_id));
    identity.append(starIcon(kind), info);
    const share = counts && total?.calls ? percent(counts.calls, total.calls) : "—";
    const shareName = t("占全部角色执行次数", "Share of all role executions");
    const shareText = counts && total?.calls ? share + " · " + number(counts.calls) + " / " + number(total.calls) + t(" 次", " executions")
      : t("未知", "Unknown");
    const reading = [shareName + " " + shareText, t("已上报 Token ", "Reported tokens ") + tokens(counts),
      counts && coverage(counts)].filter(Boolean).join("\n");
    if (canOpen) {
      const owner = session.connection;
      const action = session.allows("profile_save") ? t("编辑角色", "Edit role") : t("查看角色", "View role");
      row.setAttribute("aria-label", Array.from(info.children, part => part.textContent).join(" · "));
      visualHint(row, action + "\n" + reading);
      row.setAttribute("aria-haspopup", "dialog");
      row.ariaDisabled = String(busy);
      row.onclick = event => {
        if (event.detail > 1 || busy || !row.isConnected || home.panel.hidden || workspace !== session.workspace
          || owner !== session.connection || !available(session, "profiles")) return;
        manage(summary);
      };
    } else row.title = reading;
    const calls = element("span", "", "call-share");
    const line = element("span", "", "line");
    line.append(element("strong", counts ? number(counts.calls) : "—"), element("span", share));
    calls.append(line);
    if (counts && total?.calls) {
      const track = meter(shareName, Number(counts.calls) / Number(total.calls) * 100, shareText);
      track.classList.add("share-track");
      calls.append(track);
    }
    const reported = element("span", "", "reported");
    reported.append(element("strong", tokens(counts)));
    if (counts?.reported && counts.reported < counts.calls) reported.append(element("span", t("部分上报", "Partial")));
    row.append(identity, calls, reported);
    if (canOpen) row.append(starIcon("chevron"));
    const details = element("details", "", "role-identifiers");
    const label = element("summary", t("用量与来源", "Usage and source"));
    visualHint(label, reading);
    details.append(label, element("p", reading, "usage-reading"));
    for (const [label, value] of [[t("角色 ID", "Role ID"), profile_id], [t("路径", "Path"), path],
      [t("工作区键", "Workspace key"), workspace_key], [t("版本", "Revision"), summary?.revision]]) {
      if (value) {
        const field = element("p", label + " · ");
        field.append(element("code", value));
        details.append(field);
      }
    }
    return [row, details];
  }

  function render() {
    const { selected, query } = home;
    const connected = session.connection.status === "connected";
    const write = session.allows("profile_save");
    const status = session.connection.status === "connecting" ? t("正在连接，更新暂停。", "Connecting. Updates paused.")
      : !connected ? t("连接已断开，更新暂停。", "Disconnected. Updates paused.")
      : busy ? t("正在汇总本机用量…", "Reading local usage…") : "";
    home.status([status, (!connected || busy) && total && t("显示上次核实的记录。", "Showing last verified usage."), ...warnings].filter(Boolean).join(" "), busy);
    const visible = roles.filter(row => (!selected || row.kind === (selected === 1 ? "star" : "planet"))
      && (!query || [row.profile_id, row.summary?.display_name, row.path, row.workspace_key].join(" ").toLocaleLowerCase(locale).includes(query)));
    const rows: HTMLElement[] = visible.flatMap(roleRow);
    if (rows.length) {
      const header = element("div", "", "usage-row usage-head");
      header.append(element("span", t("角色与来源", "Role and source")), element("span", t("执行次数 · 全部占比", "Executions · Share of all")),
        element("span", t("已上报 Token", "Reported tokens")));
      rows.unshift(header);
    }
    const metrics = total ? [metric(t("执行次数", "Executions"), number(total.calls),
      t("实际启动后计次，角色候选切换不重复计次。", "Counted on start. Role candidate switches add no executions.")),
      metric(t("已上报 Token", "Reported tokens"), tokens(total), coverage(total)),
      metric(t("使用过的角色", "Roles used"), roles.filter(row => row.counts?.calls).length.toLocaleString(locale))] : [];
    const empty = !connected || busy ? "" : !total || warnings.length ? t("没有可展示的角色记录", "No role data available")
      : t("还没有角色，先创建一颗恒星或行星。", "Create a star or planet to get started.");
    const next = write ? action("plus", t("新建全局角色", "New global role"), () => manage("global"))
      : connected && available(session, "profiles") ? action("star", t("查看目录", "View catalog"), () => manage()) : undefined;
    home.show(rows, metrics, !!roles.length, empty, next);
  }

  async function reload() {
    const token = ++epoch;
    const { connection } = session;
    if (workspace !== session.workspace || connection.status === "connected" && !available(session, "profiles")) {
      roles = [];
      total = undefined;
      warnings = [];
    }
    workspace = session.workspace;
    busy = available(session, "profiles");
    if (!busy) {
      if (connection.status === "connected") warnings = [available(session, "profiles")
        ? t("本次连接不支持用量统计。", "Usage is unavailable on this connection.")
        : t("本次连接没有角色读取权限。", "This connection cannot read roles.")];
      return render();
    }
    render();
    const owns = session.selectionGuard();
    const current = () => token === epoch && owns() && !home.panel.hidden;
    const [usage, projects, directory] = await Promise.all([
      readUsage(current), readProjects(session, current), configuredRoles(session, current),
    ]);
    if (!current()) return;
    warnings = [];
    if (!usage) warnings.push(t("用量读取失败，请刷新重试。", "Usage could not be read. Refresh to retry."));
    else if (usage.partial) warnings.push(t("部分会话无法读取，次数与占比仅覆盖可读记录。", "Some conversations are unreadable. Counts and shares cover readable records only."));
    if (directory.incomplete) warnings.push(t("部分角色配置无法核实，可从角色管理查看。", "Some roles could not be verified. Check Manage roles."));
    total = usage?.total;
    const data = usage?.roles ?? new Map<string, Role>();
    // The Core keys by verified directory identity. Only a matching indexed
    // path may join current workspace/project profiles to historical rows.
    let currentKey = "";
    const localHistory = new Set<string>();
    const currentPath = directoryPath(workspace);
    for (const [id, path] of projects) if (directoryPath(path) === currentPath) currentKey = id;
    for (const role of data.values()) {
      if (!role.workspace_key) continue;
      const path = projects.get(role.workspace_key);
      if (path) role.path = path;
      const { kind, scope, profile_id } = role;
      localHistory.add(key({ kind, scope, profile_id }));
    }
    let unknown = false;
    for (const { summary, kind } of directory.configured) {
      const { profile_id, scope } = summary;
      const local = scope !== "global";
      const identity = { kind, scope, profile_id, ...(local && currentKey && { workspace_key: currentKey }) };
      const id = key(identity);
      const row = data.get(id) ?? identity;
      const uncertain = local && !currentKey && localHistory.has(id);
      unknown ||= uncertain;
      const counts = usage && !usage.partial && !uncertain ? { counts: zero() } : {};
      data.set(id, { ...counts, ...row, summary, ...(local && { path: workspace }) });
    }
    if (unknown) warnings.push(t("无法核对当前项目标识，项目角色与历史用量分开显示。", "Project identity unverified. Local roles and past usage are shown separately."));
    roles = [...data.values()].sort((a, b) => {
      const left = a.counts?.calls ?? 0n;
      const right = b.counts?.calls ?? 0n;
      return left !== right ? left > right ? -1 : 1 : compareBusinessIds(a.profile_id, b.profile_id);
    });
    busy = false;
    render();
  }

  function reset() {
    if (session.connection.status === "connected" || workspace !== session.workspace) {
      roles = [];
      total = undefined;
      warnings = [];
    }
    if (!home.panel.hidden) void reload();
  }

  return { panel: home.panel, title: home.title, reset, reload, hide() { epoch++; home.hide(); } };
}
