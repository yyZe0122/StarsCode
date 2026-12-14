import { createProfileReader, profileDescription, profileProblem, sameProfile } from "./profiles";
import { profileUsesAntigravity } from "./profile-types";
import type { ThreadSession } from "./session";
import { element } from "./turn";
import type { ProfileRef, ProfileScope, ProfileSummary, ProfileV1, WorkflowNode } from "./types";
import type { WorkflowProfileRequest } from "./workflow-node-editor";
import "./profile-picker.css";

const layers = { global: "全局", workspace: "工作区", project: "项目" };
const scopes: ProfileScope[] = ["project", "workspace", "global"];
type Declaration = Pick<ProfileV1, "kind" | "binding" | "fallbacks" | "input_modalities" | "output_modalities">;

function key(ref: ProfileRef) {
  return [ref.scope, ref.profile_id, ref.revision].join("/");
}

function mismatch(node: WorkflowNode, profile: Declaration) {
  if (node.kind !== profile.kind) return "模板种类与节点不符。";
  if (profileUsesAntigravity(profile)) return "Antigravity CLI 仅支持普通文本对话，不能用于群星系统。";
  if (node.model !== undefined && profile.binding.slot !== "default") return "此模板已锁定模型，请先清除节点模型。";
  if (node.inputs?.some(p => !profile.input_modalities.includes(p.modality))) return "模板不支持此节点的输入模态。";
  if (node.outputs?.some(p => !profile.output_modalities.includes(p.modality))) return "模板不支持此节点的输出模态。";
}

// An ID is safe to expose only after every participating layer has covered
// it. A truncated physical page can be short, even when another layer is full.
async function directory(reader: ReturnType<typeof createProfileReader>, ceiling: ProfileScope, after?: string) {
  const winners = new Map<string, ProfileSummary>();
  let next: string | undefined;
  for (const scope of scopes.slice(scopes.indexOf(ceiling))) {
    const page = await reader.list(scope, after);
    if (page.truncated && (!next || page.next_after_id < next)) next = page.next_after_id;
    for (const row of page.profiles) {
      if (row.state === "active" && !winners.has(row.profile_id)) winners.set(row.profile_id, row);
    }
  }
  const ids = Array.from(winners.keys()).filter(id => !next || id <= next).sort();
  if (ids.length > 50) next = ids[49];
  return { rows: ids.slice(0, 50).map(id => winners.get(id)!), next };
}

export function createWorkflowProfilePicker(session: ThreadSession) {
  // Retain only the declarations needed if ports change after a choice.
  const known = new Map<string, Declaration>();
  let dismiss: (() => void) | undefined;

  function check(node: WorkflowNode) {
    const declaration = node.profile_ref && known.get(key(node.profile_ref));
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
    const title = layers[scope] + "群星系统 · 选择" + (node.kind === "star" ? "恒星" : "行星");
    dialog.setAttribute("aria-label", title);
    const close = element("button", "取消", "quiet");
    header.append(element("h2", title), element("span", node.node_id), close);
    const panel = element("section", "", "role-directory");
    const nav = element("nav");
    const count = element("span");
    const refresh = element("button", "刷新", "quiet");
    nav.append(count, refresh);
    const list = element("ul");
    const pages = element("nav");
    const prev = element("button", "上一页", "quiet");
    const next = element("button", "下一页", "quiet");
    pages.append(prev, next);
    panel.append(nav, list, pages);
    const detail = element("section", "", "role-detail");
    detail.tabIndex = 0;
    detail.setAttribute("aria-label", "模板详情");
    const footer = element("footer");
    const status = element("span");
    status.setAttribute("role", "status");
    const choose = element("button", "绑定此版本", "primary");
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
      detail.textContent = "正在核对模板版本…";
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
        status.textContent = problem ?? "请核对来源、提示词与权限。绑定只修改此节点的模板引用。";
        if (problem) return;
        choose.disabled = false;
        choose.onclick = async () => {
          if (!reader.current() || choose.disabled) return;
          choose.disabled = true;
          status.textContent = "正在复核各层活动版本…";
          try {
            const page = await directory(reader, scope, cursors[index]);
            if (!reader.current()) return;
            if (!page.rows.some(r => sameProfile(ref, r))) throw { code: "profile_conflict" };
            cancel();
            const { kind, binding, input_modalities, output_modalities } = profile;
            known.set(key(ref), { kind, binding, input_modalities, output_modalities,
              ...(profile.fallbacks && { fallbacks: profile.fallbacks }) });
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
      count.textContent = "正在读取…";
      detail.textContent = "选择模板查看详情。仅列出本层及更低层中，同 ID 优先级最高的活动版本。";
      status.textContent = "按节点种类及已声明的端口模态核对。";
      try {
        const page = await directory(reader, scope, cursors[index]);
        if (!reader.current()) return;
        cursors.length = index + 1;
        if (page.next) cursors.push(page.next);
        count.textContent = "第 " + (index + 1) + " 页 · " + page.rows.length + " 项";
        next.disabled = !page.next;
        next.onclick = () => void load(index + 1);
        if (!page.rows.length) detail.textContent = page.next ? "本页没有活动模板，请继续翻页。" : "本页没有活动模板。";
        for (const row of page.rows) {
          const li = element("li");
          const button = element("button", "", "quiet");
          button.type = "button";
          const selected = node.profile_ref && sameProfile(row, node.profile_ref);
          button.append(element("strong", row.display_name), element("code", row.profile_id),
            element("span", layers[row.scope] + (selected ? " · 已绑定" : "")), element("code", row.revision.slice(0, 12)));
          button.onclick = () => void inspect(row, button, index);
          li.append(button);
          list.append(li);
        }
      } catch (error) {
        if (!reader.current()) return;
        count.textContent = "读取失败";
        detail.textContent = profileProblem(error);
      }
      prev.disabled = index === 0;
      prev.onclick = () => void load(index - 1);
    }

    refresh.onclick = () => void load(0);
    dialog.show();
    if (ack.capabilities.includes("agent_profiles_read")) void load(0);
    else {
      refresh.disabled = prev.disabled = next.disabled = choose.disabled = true;
      status.textContent = "本次连接不能读取模板，请取消选择。";
      close.focus();
    }
  }

  return { pick, check, close: () => dismiss?.() };
}
