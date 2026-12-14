import { t, locale } from "./i18n";
import { element, modelHint } from "./turn";
import type {
  BridgeError, WorkflowDiagnostic, WorkflowDiagnosticField, WorkflowDiagnosticReason,
  WorkflowNodePreflight, WorkflowPreflightResult, WorkflowV1,
} from "./types";
import { workflowBlockedReasons, workflowErrorCodes } from "./workflow-types";

export type WorkflowLocation = {
  field?: WorkflowDiagnosticField;
  node_id?: string;
  edge_id?: string;
};

// Keep the array position. Physical declarations may contain several items with
// the same ID, and a diagnostic never tells us which occurrence was intended.
export function resolveWorkflowLocation(graph: WorkflowV1, target: WorkflowLocation) {
  const { node_id, edge_id } = target;
  if (node_id !== undefined && edge_id !== undefined) return;
  if (node_id === undefined && edge_id === undefined) return { kind: "graph" } as const;
  const ids = node_id !== undefined ? graph.nodes.map(n => n.node_id) : graph.edges.map(e => e.edge_id);
  const id = node_id ?? edge_id!;
  const index = ids.indexOf(id);
  if (index < 0 || index !== ids.lastIndexOf(id)) return;
  return { kind: node_id !== undefined ? "node" : "edge", index } as const;
}

const issues: Record<WorkflowDiagnosticReason, string> = {
  profile_conflict: t("引用的模板版本已失效或被遮蔽", "The referenced template version is invalid or overridden"),
  "expected an active profile of the same kind": t("需要同种类且已启用的模板", "An active template of the same kind is required"),
  "profile does not accept this modality": t("模板不支持声明的输入模态", "The template does not support the declared input modality"),
  "profile does not produce this modality": t("模板不支持声明的输出模态", "The template does not support the declared output modality"),
  "budget out of range": t("额度超出范围", "Limit out of range"),
  "duplicate node": t("节点 ID 重复", "Duplicate node ID"),
  "only stars and planets require a profile": t("恒星与行星必须绑定模板，人工门不能绑定", "Stars and planets require a template. Human gates cannot use one"),
  "multiple stars": t("只能有一颗恒星", "Only one star is allowed"),
  "cannot declare required, retries or inputs": t("恒星不能设置必经、重试或输入端口", "Stars cannot have a required flag, retries or input ports"),
  "cannot declare retries or outputs": t("人工门不能设置重试或输出端口", "Human gates cannot have retries or output ports"),
  "duplicate port": t("同方向端口 ID 重复", "Duplicate port ID in the same direction"),
  "expected one star and at least one planet": t("需要一颗恒星和至少一颗行星", "One star and at least one planet are required"),
  "duplicate edge": t("连线 ID 重复", "Duplicate edge ID"),
  "missing or forbidden endpoint": t("端点缺失、自连或指向恒星",
    "An endpoint is missing, the edge connects a node to itself or the target is a star"),
  "only artifact edges connect ports": t("仅产物边可连接端口", "Only artifact edges can connect ports"),
  "only rework edges have a trigger or budget": t("仅返工边可设置触发条件或额度", "Only rework edges can have a trigger or limit"),
  "expected one delegation from the star per planet": t("每颗行星需恰好一条来自恒星的委派边", "Each planet needs exactly one delegation edge from the star"),
  "expected matching output and unconnected input": t("端口不存在、类型或模态不匹配，或输入已有生产者",
    "A port is missing, types or modalities differ, or the input already has a producer"),
  "invalid endpoints or trigger": t("返工端点或触发条件无效", "Invalid rework endpoint or trigger"),
  "duplicate rework": t("相同起点和终点的返工边重复", "Duplicate rework edge with the same source and target"),
  "missing delegation": t("行星缺少来自恒星的委派", "The star has not delegated to this planet"),
  "missing producer": t("输入端口缺少生产者", "Input port has no producer"),
  "missing terminal": t("请指定终点", "Choose a terminal node"),
  "expected a distinct non-star sink": t("终点须唯一、存在、非恒星且没有阶段或产物后继",
    "Each terminal must be a distinct existing node other than the star, with no outgoing prerequisite or artifact edges"),
  "cycle outside rework edges": t("除返工边外仍存在环", "A cycle remains after excluding rework edges"),
  "expected a strict predecessor": t("返工目标须为前驱行星", "Rework must target an upstream planet"),
  "unreachable from star": t("从恒星无法到达", "Unreachable from the star"),
  "no path to a terminal": t("必经阶段无法到达终点", "A required stage cannot reach a terminal"),
  "cannot cover the required stages": t("总尝试次数不足以覆盖必要阶段", "Too few attempts to cover all required stages"),
  "project changes the host graph": t("项目覆盖更改了原图结构", "The project override changed the graph structure"),
  "project raises a budget": t("项目覆盖提高了预算", "The project override raised a limit"),
  "project changes a node or raises retries": t("项目覆盖修改了节点或提高了重试次数", "The project override changed a node or increased its retries"),
  "project changes an edge or raises reworks": t("项目覆盖修改了连线或提高了返工次数", "The project override changed an edge or increased its rework limit"),
  "expected one UTF-8 object within 128 KiB": t("需要 128 KiB 以内的单个 UTF-8 对象", "Expected a single UTF-8 object up to 128 KiB"),
  "invalid Unicode escape": t("Unicode 转义无效", "Invalid Unicode escape"),
  "expected an object": t("需要对象", "Expected an object"),
  "expected a field name": t("缺少字段名", "Missing field name"),
  "unknown or repeated field": t("字段未知或重复", "Unknown or duplicate field"),
  "expected a non-empty value": t("字段不能为空", "Field cannot be empty"),
  "invalid value": t("值无效", "Invalid value"),
  "missing field": t("缺少字段", "Missing field"),
  "only a rework edge has a budget": t("仅返工边可设置额度", "Only rework edges can have a limit"),
  "normalized JSON exceeds 128 KiB": t("规范化后的图超出 128 KiB", "Normalized graph exceeds 128 KiB"),
  "expected version 1": t("仅支持格式版本 1", "Only format version 1 is supported"),
  "invalid identifier": t("标识无效", "Invalid ID"),
  "invalid name": t("名称无效", "Invalid name"),
  "invalid state": t("状态无效", "Invalid state"),
  "expected at most 64 nodes": t("节点超过 64 个", "More than 64 nodes"),
  "expected at most 256 edges": t("连线超过 256 条", "More than 256 edges"),
  "invalid node kind": t("节点种类无效", "Invalid node kind"),
  "invalid reference": t("引用无效", "Invalid reference"),
  "coordinate out of range": t("布局坐标超出范围", "Layout coordinates out of range"),
  "invalid port declaration": t("端口声明无效", "Invalid port declaration"),
  "invalid edge kind": t("连线类型无效", "Invalid edge type"),
  "invalid trigger": t("触发条件无效", "Invalid trigger"),
};

export function diagnosticText(d: WorkflowDiagnostic) {
  const where = d.node_id ? t("节点 ", "Node ") + d.node_id : d.edge_id ? t("连线 ", "Edge ") + d.edge_id : t("群星系统", "Workflows");
  const hint = d.field === "model" && d.reason === "invalid reference" ? t("请核对已保存目录中的实例与模型键", "Check the instance and model key in the saved catalog")
    : d.field === "model" && d.reason === "invalid value" ? t("请核对模板固定绑定，或清除节点模型", "Check the model fixed by the template or clear the node model") : issues[d.reason];
  return `${where} · ${d.field} · ${hint}`;
}

const codes = new Set<string>(workflowErrorCodes);

export function workflowProblem(error: unknown, render?: (d: WorkflowDiagnostic) => HTMLElement) {
  const failure = error as BridgeError | undefined;
  const code = failure && codes.has(failure.code) ? failure.code : "command_failed";
  const message = code === "workflow_conflict" || code === "not_found" ? t("版本已变化或不再生效，请刷新目录后重选。",
    "This version changed or is no longer effective. Refresh the catalog and select it again.")
    : code === "protocol_error" ? t("无法核实返回的群星系统数据，请刷新目录后重选。",
      "Could not verify the returned workflow data. Refresh the catalog and select again.")
    : code === "invalid_workspace" ? t("请核对工作区路径。", "Check the workspace path.")
    : code === "workflow_invalid" ? t("群星系统无效，可切换到具体层查看可读取的声明。",
      "Invalid workflow. Switch to a specific scope to see the declarations that can be read.")
    : t("操作失败，请核对群星系统和连接后重试。", "The action failed. Check the workflow and connection before retrying.");
  const request = failure?.request_id;
  const id = request && /^[0-9a-f]{32}$/.test(request) ? request : "";
  const problem = element("div", [message, code, id].filter(Boolean).join(" · "), "workflow-error");
  problem.setAttribute("role", "alert");
  const diagnostic = failure?.diagnostic;
  if (id && code === "workflow_invalid" && diagnostic) {
    problem.append(render ? render(diagnostic) : element("p", diagnosticText(diagnostic)));
  }
  return problem;
}

const reasons: Record<WorkflowNodePreflight["reason"], string> = {
  supported: t("支持本节点", "Supported for this node"),
  parent_call_required: t("待实际父调用确认", "Requires verification against the actual parent call"),
  worktree_check_required: t("待核验独立检出", "Isolated worktree check pending"),
  human_approval_required: t("需人工审批", "Human approval required"),
  ...workflowBlockedReasons,
};

export function workflowReport(result: WorkflowPreflightResult, locate: (target: WorkflowLocation) => boolean) {
  const report = element("section", "", "workflow-report");
  const basis = result.basis === "running" ? t("新会话已加载", "Configuration loaded for new conversations") : t("新会话预览，启动时重新核对", "Preview for new conversations. Core checks again at launch");
  report.append(element("h3", (locale === "zh-CN" ? `逐节点预检 · ${basis}` : `Node preflight · ${basis}`)));
  const states = { allowed: t("允许", "Allowed"), conditional: t("有条件", "Conditional"), blocked: t("已拒绝", "Blocked") };
  for (const { node_id, driver, state, reason } of result.nodes) {
    const button = element("button", "", "quiet");
    button.dataset.state = state;
    const explanation = modelHint(reason) || reasons[reason];
    button.append(element("strong", states[state]), element("code", node_id), element("span", driver ? t("后端 ", "Driver ") + driver : "—"),
      element("span", locale === "zh-CN" ? `${explanation}（${reason}）` : `${explanation} (${reason})`));
    button.title = t("定位节点 ", "Locate node ") + node_id;
    button.onclick = () => locate(reason === "profile_conflict" ? { node_id, field: "profile_ref" } : { node_id });
    report.append(button);
  }
  return report;
}
