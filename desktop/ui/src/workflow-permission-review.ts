import { t } from "./i18n";
import { fallbackSummary } from "./model-budget";
import { limits } from "./profile-presets";
import { element } from "./turn";
import type { Mode, WorkflowNodePermission, WorkflowPermissionPlan, WorkflowPreflightResult, WorkflowV1 } from "./types";
import { nodeLabel } from "./workflow-permissions";

// Core includes the configuration domain and physical workspace identity in
// the digest, as well as the exact revisions, choices, recipients and grants.
const temporary = new Set<string>();
const key = (digest: string) => "starscode.workflow-permission." + digest;
function remembered(mode: Mode, digest: string) {
  if (mode === "ephemeral") return temporary.has(digest);
  try { return localStorage.getItem(key(digest)) === digest; } catch { return false; }
}

export type LaunchConsent = { digest?: string; remember?: boolean; remembered?: boolean };

export function stillApproved(mode: Mode, plan: WorkflowPermissionPlan | undefined, consent: LaunchConsent) {
  if (!plan) return consent.digest === undefined;
  return plan.digest === consent.digest && (!consent.remembered || remembered(mode, plan.digest));
}

export function rememberPermission(mode: Mode, consent: LaunchConsent) {
  if (!consent.remember || !consent.digest) return;
  if (mode === "ephemeral") temporary.add(consent.digest);
  else {
    try { localStorage.setItem(key(consent.digest), consent.digest); } catch { /* Ask again on the next launch. */ }
  }
}

function warnings(plan: WorkflowPermissionPlan, graph: WorkflowV1, automatic: boolean) {
  const models = new Map<string, WorkflowNodePermission[]>();
  const rows: HTMLElement[] = [];
  const star = plan.nodes.find(n => n.permissions.includes("task"))!;
  const routed = automatic && !graph.nodes.some(n => n.kind === "star" && n.model)
    && !plan.share_task_reports && !plan.nodes.some(n => n.intent);
  for (const node of plan.nodes) {
    if (node === star ? node.driver === "native" : node.read_only !== "instruction") continue;
    if (!models.has(node.model)) models.set(node.model, []);
    models.get(node.model)!.push(node);
  }
  for (const [model, nodes] of models) {
    const row = element("p", "", "workflow-start-warning");
    const driver = nodes[0].driver === "codex" ? "Codex" : "Claude Code";
    const names = nodes.filter(n => n !== star).map(n => nodeLabel(graph, n.node_id)).join(t("、", ", "));
    row.append(element("bdi", model), t(`（${driver}）不支持强制只读，`, ` (${driver}) cannot enforce read-only mode. `),
      nodes.includes(star) ? t("由该模型担任恒星时仍可能直接写入文件。", "As the star, this model may write files directly. ") : "");
    if (names) row.append(element("bdi", names), t("有写入风险。", " may write files."));
    if (routed && nodes.includes(star)) row.append(t("有多个候选时，实际恒星可能与预选模型不同。",
      " With multiple candidates, the selected star may differ from this preview."));
    rows.push(row);
  }
  if (routed && star.driver === "native") rows.push(element("p",
    t("有多个候选时可能换用其他模型。若选中 Codex 或 Claude Code 担任恒星，仍有直接写入文件的风险。",
      "Automatic selection may pick another candidate. Codex or Claude Code as the star may write files directly."), "workflow-start-warning"));
  const row = element("p", plan.share_task_reports ? t("接收恒星 · ", "Recipient star · ")
    : t("若开启共享，预选恒星 · ", "Star preview if sharing is enabled · "), "workflow-muted");
  row.append(element("bdi", nodeLabel(graph, star.node_id)), " · ", element("bdi", star.model));
  rows.push(row);
  const sources = element("p", t("发送行星与文本端口 · ", "Sending planets and text ports · "), "workflow-muted");
  for (const node of graph.nodes) {
    if (node.kind !== "planet") continue;
    const grant = plan.nodes.find(n => n.node_id === node.node_id)!;
    const ports = (node.outputs ?? []).filter(p => p.modality === "text").map(p => p.port_id);
    if (sources.childElementCount) sources.append(" · ");
    sources.append(element("bdi", node.node_id), " (", element("bdi", grant.model), " / ",
      element("bdi", ports.join(", ") || t("仅简报", "report only")), ")");
  }
  rows.push(sources);
  return rows;
}

export function permissionReview(mode: Mode, current: () => boolean, automatic: () => boolean) {
  const host = element("section", "", "workflow-permission-review");
  host.setAttribute("aria-live", "polite");
  let cancel: (() => void) | undefined;
  function show(report?: WorkflowPreflightResult, graph?: WorkflowV1) {
    cancel?.();
    host.replaceChildren();
    const hint = report && fallbackSummary(report);
    if (hint) host.append(element("p", hint, "workflow-muted"));
    const plan = report?.permission_plan;
    if (!plan || !graph) return;
    host.append(...warnings(plan, graph, automatic()));
    if (plan.requires_confirmation && remembered(mode, plan.digest)) {
      const forget = element("button", t("取消记住本星链的权限", "Forget permissions for this chain"), "quiet");
      forget.type = "button";
      forget.onclick = () => {
        if (!current() || !host.contains(forget)) return;
        if (mode === "ephemeral") temporary.delete(plan.digest);
        else try { localStorage.removeItem(key(plan.digest)); }
        catch {
          forget.textContent = t("取消记住失败，请重试", "Could not forget permissions. Try again");
          return;
        }
        forget.remove();
      };
      host.append(forget);
    }
  }
  async function approve(report: WorkflowPreflightResult, graph: WorkflowV1, strictAcceptance: boolean, newlyCreated = false): Promise<LaunchConsent | undefined> {
    const plan = report.permission_plan;
    show(report, graph);
    if (!plan) return {};
    const { digest } = plan;
    const known = plan.requires_confirmation && remembered(mode, digest);
    const needsGrant = plan.requires_confirmation && !known;
    if (!needsGrant && !newlyCreated) return { digest, remembered: known };
    const panel = element("div", "", "workflow-permission-confirm");
    const extra = plan.nodes.filter(n => n.added_permissions.length)
      .map(n => element("p", [nodeLabel(graph, n.node_id), n.model, limits(n.added_permissions)].join(" · ")));
    const remember = element("input");
    remember.type = "checkbox";
    const label = element("label");
    label.append(remember, mode === "ephemeral" ? t("仅本窗口记住此星链的权限", "Remember this chain in this window")
      : t("记住此项目中这条星链的权限", "Remember permissions for this chain in this project"));
    const back = element("button", t("取消", "Cancel"), "quiet");
    const accept = element("button", needsGrant ? t("允许新增权限并启动", "Allow extra permissions and start")
      : t("确认启动", "Confirm launch"), "primary");
    back.type = accept.type = "button";
    if (strictAcceptance) panel.append(element("strong", t("本次开启严格验收，证据不足时须补证或由你接受缺口。",
      "Strict acceptance is on. Supply missing evidence or explicitly accept the gaps.")));
    if (newlyCreated) panel.append(element("strong", plan.share_task_reports
      ? t("请核对上方共享范围，本次将按授权共享。", "Review the sharing scope above. This run will share as authorized.")
      : t("本次不共享行星简报和正文。", "This run will share no planet reports or output content.")));
    if (needsGrant) panel.append(element("strong", t("本次新增权限", "Additional permissions")), ...extra,
      element("p", t("不会更改角色，工具操作仍按原规则审批。", "Roles stay unchanged. Tool approvals still apply.")), label);
    panel.append(back, accept);
    host.append(panel);
    back.focus();
    return new Promise(resolve => {
      const finish = (value?: LaunchConsent) => {
        panel.remove();
        cancel = undefined;
        resolve(value);
      };
      cancel = () => finish();
      back.onclick = () => { if (host.contains(panel)) finish(); };
      accept.onclick = event => {
        if (event.detail > 1 || !host.contains(panel) || !current()) return;
        finish({ digest, remember: needsGrant && remember.checked, remembered: known });
      };
    });
  }
  return { host, show, approve, cancel: () => cancel?.(), waiting: () => !!cancel };
}
