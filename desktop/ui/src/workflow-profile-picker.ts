import { compareBusinessIds } from "./business-id";
import { iconButton, iconReason } from "./star-icons";
import { t, locale } from "./i18n";
import { bindContextMenu, controlItem, copyItem } from "./context-menu";
import { createProfileReader, profileDescription, profileProblem, sameProfile } from "./profiles";
import { profileUsesAntigravity } from "./profile-types";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { ProfileRef, ProfileScope, ProfileSummary, ProfileV1, WorkflowNode } from "./types";
import type { WorkflowProfileRequest } from "./workflow-node-editor";
import "./profile-picker.css";

const layers = { global: t("全局", "Global"), workspace: t("工作区", "Workspace"), project: t("项目", "Project") };
const scopes: ProfileScope[] = ["project", "workspace", "global"];
type Declaration = Pick<ProfileV1, "display_name" | "kind" | "binding" | "fallbacks" | "input_modalities" | "output_modalities">;

function key(ref: ProfileRef) {
  return JSON.stringify([ref.scope, ref.profile_id, ref.revision]);
}

function mismatch(node: WorkflowNode, profile: Declaration) {
  if (node.kind !== profile.kind) return t("模板种类与节点不符。", "The template kind does not match the node.");
  if (profileUsesAntigravity(profile)) return t("Antigravity CLI 仅支持普通文本对话，不能用于群星系统。",
    "Antigravity CLI supports regular text conversations only. It cannot run workflows.");
  if (node.model !== undefined && profile.binding.slot !== "default") return t("此模板已锁定模型，请先清除节点模型。", "This template fixes the model. Clear the node model first.");
  if (node.inputs?.some(p => !profile.input_modalities.includes(p.modality))) return t("模板不支持此节点的输入模态。", "The template does not support this node’s input modalities.");
  if (node.outputs?.some(p => !profile.output_modalities.includes(p.modality))) return t("模板不支持此节点的输出模态。", "The template does not support this node’s output modalities.");
}

// An ID is safe to expose only after every participating layer has covered
// it. A truncated physical page can be short, even when another layer is full.
export async function workflowProfilePage(reader: ReturnType<typeof createProfileReader>, ceiling: ProfileScope, after?: string) {
  const winners = new Map<string, ProfileSummary>();
  const occupied: string[] = [];
  let next: string | undefined;
  for (const scope of scopes.slice(scopes.indexOf(ceiling))) {
    const page = await reader.list(scope, after);
    if (page.truncated && compareBusinessIds(page.next_after_id, after ?? "") <= 0) throw { code: "protocol_error" };
    if (page.truncated && (!next || compareBusinessIds(page.next_after_id, next) < 0)) next = page.next_after_id;
    for (const row of page.profiles) {
      occupied.push(row.profile_id);
      if (row.state === "active" && !winners.has(row.profile_id)) winners.set(row.profile_id, row);
    }
  }
  const ids = Array.from(winners.keys()).filter(id => !next || compareBusinessIds(id, next) <= 0).sort(compareBusinessIds);
  if (ids.length > 50) next = ids[49];
  return { rows: ids.slice(0, 50).map(id => winners.get(id)!), next, occupied };
}

export function createWorkflowProfilePicker(session: ThreadSession) {
  // Keep card labels and port constraints per exact physical version.
  // Prompt text only lives in the currently selected inspector.
  const known = new Map<string, Declaration>();
  let dismiss: (() => void) | undefined;

  function remember(ref: ProfileRef, profile: ProfileV1) {
    const { display_name, kind, binding, input_modalities, output_modalities } = profile;
    known.set(key(ref), { display_name, kind, binding, input_modalities, output_modalities,
      ...(profile.fallbacks && { fallbacks: profile.fallbacks }) });
  }

  function lookup(node: WorkflowNode) {
    return node.profile_ref && known.get(key(node.profile_ref));
  }

  function check(node: WorkflowNode) {
    const declaration = lookup(node);
    if (declaration) return mismatch(node, declaration);
  }

  function pick(request: WorkflowProfileRequest) {
    if (dismiss || !request.current()) return;
    const { scope, node } = request;
    const { workspace, connection } = session;
    if (connection.status !== "connected") return;
    const ack = connection.negotiated;
    const dialog = element("dialog", "", "profile-picker workflow-role-picker");
    const valid = () => dialog.open && request.current() && connection === session.connection
      && workspace === session.workspace && connection.negotiated === ack;
    const header = element("header");
    const title = locale === "zh-CN"
      ? `${layers[scope]}群星系统 · 选择${node.kind === "star" ? "恒星" : "行星"}`
      : `${layers[scope]} workflow · Choose a ${node.kind === "star" ? "star" : "planet"}`;
    dialog.setAttribute("aria-label", title);
    const close = iconButton(element("button", "", "quiet"), "close", t("取消选择", "Cancel selection"));
    header.append(element("h2", title), element("span", node.node_id), close);
    const panel = element("section", "", "role-directory");
    const nav = element("nav");
    const count = element("span");
    const refresh = iconButton(element("button", "", "quiet"), "refresh", t("刷新角色目录", "Refresh role catalog"));
    nav.append(count, refresh);
    const list = element("ul");
    const pages = element("nav");
    const prev = element("button", t("上一页", "Previous"), "quiet");
    const next = element("button", t("下一页", "Next"), "quiet");
    pages.append(prev, next);
    panel.append(nav, list, pages);
    const detail = element("section", "", "role-detail");
    detail.tabIndex = 0;
    detail.setAttribute("aria-label", t("模板详情", "Template details"));
    const footer = element("footer");
    const status = element("span");
    status.setAttribute("role", "status");
    const choose = element("button", t("绑定此版本", "Bind this version"), "primary");
    for (const button of [close, refresh, prev, next, choose]) button.type = "button";
    footer.append(status, choose);
    dialog.append(header, panel, detail, footer);
    request.trigger.closest("dialog")!.append(dialog);
    function cancel() {
      dismiss = undefined;
      dialog.close();
      dialog.remove();
      request.trigger.focus();
    }
    dismiss = cancel;
    close.onclick = cancel;
    dialog.oncancel = event => { event.preventDefault(); cancel(); };
    const cursors: (string | undefined)[] = [undefined];
    let epoch = 0;
    function begin() {
      const token = ++epoch;
      choose.disabled = true;
      choose.onclick = null;
      return createProfileReader(session, () => token === epoch && valid());
    }

    async function inspect(row: ProfileSummary, button: HTMLButtonElement, index: number) {
      if (!valid() || !list.contains(button)) return;
      const reader = begin();
      list.querySelector("[aria-current]")?.removeAttribute("aria-current");
      button.setAttribute("aria-current", "true");
      detail.textContent = t("正在核对模板版本…", "Checking template version…");
      detail.focus();
      status.textContent = "";
      try {
        const item = await reader.get(row, row.scope);
        if (!reader.current()) return;
        const { ref, profile } = item;
        if (profile.state !== "active") throw { code: "profile_conflict" };
        detail.replaceChildren(element("h3", profile.display_name, "profile-name"), profileDescription(item));
        detail.scrollTop = 0;
        const problem = mismatch(node, profile);
        status.textContent = problem ?? t("请核对来源、提示词与权限。绑定只修改此节点的模板引用。",
          "Check the source, prompt and permissions. Binding updates only this node’s template reference.");
        if (problem !== undefined) return;
        choose.disabled = false;
        choose.onclick = async () => {
          if (!reader.current() || choose.disabled) return;
          choose.disabled = true;
          status.textContent = t("正在复核各层活动版本…", "Rechecking active versions across scopes…");
          try {
            const page = await workflowProfilePage(reader, scope, cursors[index]);
            if (!reader.current()) return;
            if (!page.rows.some(r => sameProfile(ref, r))) throw { code: "profile_conflict" };
            cancel();
            remember(ref, profile);
            request.choose(ref);
          } catch (error) {
            if (reader.current()) status.textContent = profileProblem(error);
          }
        };
      } catch (error) {
        if (reader.current()) detail.textContent = profileProblem(error);
      }
    }

    async function load(index: number) {
      if (!valid()) return;
      const reader = begin();
      refresh.focus();
      prev.disabled = next.disabled = true;
      list.replaceChildren();
      count.textContent = t("正在读取…", "Loading…");
      detail.textContent = t("选择模板查看详情。仅列出本层及更低层中，同 ID 优先级最高的活动版本。",
        "Choose a template to see details. For each ID, only the highest-priority active version in this scope or below is listed.");
      status.textContent = t("按节点种类及已声明的端口模态核对。", "Check the node kind and declared port modalities.");
      try {
        const page = await workflowProfilePage(reader, scope, cursors[index]);
        if (!reader.current()) return;
        cursors.length = index + 1;
        if (page.next) cursors.push(page.next);
        count.textContent = locale === "zh-CN"
          ? `第 ${index + 1} 页 · ${page.rows.length} 项`
          : `Page ${index + 1} · Items ${page.rows.length}`;
        next.disabled = !page.next;
        next.onclick = () => void load(index + 1);
        if (!page.rows.length) detail.textContent = page.next ? t("本页没有活动模板，请继续翻页。", "No active templates on this page. Try the next page.") : t("本页没有活动模板。", "No active templates on this page.");
        for (const row of page.rows) {
          const li = element("li");
          const button = element("button", "", "quiet");
          button.type = "button";
          const selected = node.profile_ref && sameProfile(row, node.profile_ref);
          button.append(element("strong", row.display_name), element("code", row.profile_id),
            element("span", layers[row.scope] + (selected ? t(" · 已绑定", " · Bound") : "")), element("code", row.revision.slice(0, 12)));
          button.onclick = () => void inspect(row, button, index);
          bindContextMenu(li, () => ({ current: valid, items: [controlItem(button, t("查看角色详情", "View role details")),
            copyItem(t("复制角色 ID", "Copy role ID"), row.profile_id)] }));
          li.append(button);
          list.append(li);
        }
      } catch (error) {
        if (!reader.current()) return;
        count.textContent = t("读取失败", "Could not load");
        detail.textContent = profileProblem(error);
      }
      prev.disabled = index === 0;
      prev.onclick = () => void load(index - 1);
    }

    refresh.onclick = () => void load(0);
    dialog.showModal();
    if (ack.capabilities.includes("profiles")) void load(0);
    else {
      refresh.disabled = prev.disabled = next.disabled = choose.disabled = true;
      status.textContent = t("本次连接不能读取模板，请取消选择。", "This connection cannot read templates. Cancel the selection.");
      iconReason(refresh, status.textContent);
      close.focus();
    }
  }

  return { pick, check, lookup, remember, close: () => dismiss?.() };
}
