import { t } from "./i18n";
import { limits, officialAccessHint } from "./profile-presets";
import { profileModelLabels } from "./profile-types";
import { starIcon } from "./star-icons";
import { element } from "./turn";
import type { Negotiated, ProfilePermission, ProfileV1 } from "./types";
import type { PresetPlan } from "./workflow-preset-batch";
import { profileOf } from "./workflow-preset-editor";
import { roleMatch, updatedPrompt } from "./workflow-preset-roles";
import { presetBudget, type WorkflowPreset } from "./workflow-presets";

// Mirror the mode and parent ceilings. Core still checks each selected backend.
function usablePermissions(profile: ProfileV1, parent?: ProfilePermission[]) {
  const readOnly = profile.mode === "plan" || profile.role === "explore";
  return profile.permission_ceiling.filter(key => key === "task" ? profile.kind === "star"
    : !readOnly && (!parent || parent.includes(key)));
}

export function presetOverview(template: WorkflowPreset, plan?: PresetPlan, ack?: Negotiated) {
  const heading = element("div", "", "preset-title");
  const route = element("div", "", "preset-route");
  const effects = element("div", "", "preset-effects");
  const roles = plan?.roles.map(profileOf);
  const budget = presetBudget(template, plan?.existing?.workflow);
  // A planet cannot add any effects beyond the coordinator's permissions.
  const grants = roles ? usablePermissions(roles[0]) : template.roles[0].permissions;
  const writes = grants.includes("file_write");
  const shell = grants.includes("shell");
  const mcp = grants.includes("mcp");
  const risk = writes || shell || mcp;
  const badge = shell ? t("可执行命令", "Commands") : writes ? t("可写文件", "File writes")
    : mcp ? "MCP" : t("角色只读", "Read-only roles");
  heading.append(element("h3", plan?.existing?.workflow.display_name ?? template.name),
    element("span", badge, "preset-badge " + (risk ? "warning" : "safe")));
  if (plan?.existing) heading.append(element("span", t("已启用", "Enabled"), "preset-badge safe"));
  if (plan) {
    const reused = plan.roles.filter(role => role.selected && role.selected !== "new").length;
    const created = plan.roles.filter(role => role.selected === "new").length;
    heading.append(element("span", t(`复用 ${reused} · 新建 ${created} 个角色`, `Roles · Reuse ${reused} · Create ${created}`), "workflow-muted"));
  }
  for (const [i, spec] of template.roles.entries()) {
    const selected = plan?.roles[i].selected;
    const profile = roles?.[i];
    const stage = element("div", "", "preset-step");
    const name = profile?.display_name ?? spec.name;
    const title = !i && profile?.mode === "agent" ? t("交付协调", "Delivery coordinator") : spec.name;
    stage.append(starIcon(spec.kind), element("strong", title));
    if (name !== title) stage.append(element("span", name));
    if (plan) {
      const label = !selected ? t("待选", "Choose") : selected === "new" ? t("新建", "New") : t("复用", "Reuse");
      stage.append(element("small", label, selected === "new" ? "new" : ""));
    }
    if (i) route.append(element("span", "→", "preset-arrow"));
    route.append(stage);
    if (profile && selected && ack && roleMatch(spec, profile, ack) === "explicit") {
      const usable = i ? usablePermissions(profile, grants) : grants;
      effects.append(element("p", [title, title !== name && name, profile.mode, limits(usable),
        ...profileModelLabels(profile), updatedPrompt(spec, profile) ? t("原版预设", "Earlier preset")
          : !spec.prompts.includes(profile.initial_prompt) && t("自定义指令，请核对详情", "Custom instructions, review details")].filter(Boolean).join(" · ")));
    }
  }
  if (template.path.includes("approval")) {
    const count = budget.reworks("approval", "document");
    route.append(element("span", "→", "preset-arrow"), element("div", t("人工验收", "Human approval"), "preset-step"));
    effects.append(element("p", ack && !ack.capabilities.includes("core")
      ? t("须由有审批权限的其他端验收。", "Approval is required on another client with approval access.")
      : t(`由你验收，可退回修改 ${count} 次。`, `You review the result and can request up to ${count} revisions.`)));
  }
  if (mcp) effects.append(element("p", officialAccessHint));
  if (writes || shell) {
    const hints = [
      t("Native 恒星可委派获准的行星执行，不能直接写入文件、运行命令或调用 MCP。",
        "A Native star delegates to authorized planets and cannot write files, run commands or call MCP directly."),
      shell && t("获准运行命令的行星可通过 Shell 修改文件。", "Planets with shell access can modify files."),
    ];
    effects.append(element("p", hints.filter(Boolean).join(" ")));
  }
  if (plan?.scope === "project") effects.append(element("p", t("项目模板可随 Git 分享，勿填凭据或宿主配置。",
      "Project templates may be shared via Git. Omit credentials and host settings.")));
  if (plan && !plan.existing) {
    effects.append(element("p", plan.scope === "global"
      ? t("全局保存，跨项目可用。普通任务也可选用行星。逐项保存，失败时保留已建项。",
        "Available across projects. Regular tasks can also use these planets. Completed saves remain if a later step fails.")
      : t("逐项保存，失败时保留已建项。", "Completed saves remain if a later step fails."), "workflow-muted"));
  }
  return [heading, element("p", template.purpose, "workflow-muted"), route, element("p", budget.summary, "workflow-muted"), effects];
}
