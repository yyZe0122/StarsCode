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
  profile_conflict: "引用的模板版本已失效或被遮蔽",
  "expected an active profile of the same kind": "需要同种类且已启用的模板",
  "profile does not accept this modality": "模板不支持声明的输入模态",
  "profile does not produce this modality": "模板不支持声明的输出模态",
  "budget out of range": "额度超出范围",
  "duplicate node": "节点 ID 重复",
  "only stars and planets require a profile": "恒星与行星必须绑定模板，人工门不能绑定",
  "multiple stars": "只能有一颗恒星",
  "cannot declare required, retries or inputs": "恒星不能设置必经、重试或输入端口",
  "cannot declare retries or outputs": "人工门不能设置重试或输出端口",
  "duplicate port": "同方向端口 ID 重复",
  "expected one star and at least one planet": "需要一颗恒星和至少一颗行星",
  "duplicate edge": "连线 ID 重复",
  "missing or forbidden endpoint": "端点缺失、自连或指向恒星",
  "only artifact edges connect ports": "仅产物边可连接端口",
  "only rework edges have a trigger or budget": "仅返工边可设置触发条件或额度",
  "expected one delegation from the star per planet": "每颗行星需恰好一条来自恒星的委派边",
  "expected matching output and unconnected input": "端口不存在、类型或模态不匹配，或输入已有生产者",
  "invalid endpoints or trigger": "返工端点或触发条件无效",
  "duplicate rework": "相同起点和终点的返工边重复",
  "missing delegation": "行星缺少来自恒星的委派",
  "missing producer": "输入端口缺少生产者",
  "missing terminal": "请指定终点",
  "expected a distinct non-star sink": "终点须唯一、存在、非恒星且没有阶段或产物后继",
  "cycle outside rework edges": "除返工边外仍存在环",
  "expected a strict predecessor": "返工目标须为前驱行星",
  "unreachable from star": "从恒星无法到达",
  "no path to a terminal": "必经阶段无法到达终点",
  "cannot cover the required stages": "总尝试次数不足以覆盖必要阶段",
  "project changes the host graph": "项目覆盖更改了原图结构",
  "project raises a budget": "项目覆盖提高了预算",
  "project changes a node or raises retries": "项目覆盖修改了节点或提高了重试次数",
  "project changes an edge or raises reworks": "项目覆盖修改了连线或提高了返工次数",
  "expected one UTF-8 object within 128 KiB": "需要 128 KiB 以内的单个 UTF-8 对象",
  "invalid Unicode escape": "Unicode 转义无效",
  "expected an object": "需要对象",
  "expected a field name": "缺少字段名",
  "unknown or repeated field": "字段未知或重复",
  "expected a non-empty value": "字段不能为空",
  "invalid value": "值无效",
  "missing field": "缺少字段",
  "only a rework edge has a budget": "仅返工边可设置额度",
  "normalized JSON exceeds 128 KiB": "规范化后的图超出 128 KiB",
  "expected version 1": "仅支持格式版本 1",
  "invalid identifier": "标识无效",
  "invalid name": "名称无效",
  "invalid state": "状态无效",
  "expected at most 64 nodes": "节点超过 64 个",
  "expected at most 256 edges": "连线超过 256 条",
  "invalid node kind": "节点种类无效",
  "invalid reference": "引用无效",
  "coordinate out of range": "布局坐标超出范围",
  "invalid port declaration": "端口声明无效",
  "invalid edge kind": "连线类型无效",
  "invalid trigger": "触发条件无效",
};

export function diagnosticText(d: WorkflowDiagnostic) {
  const where = d.node_id ? "节点 " + d.node_id : d.edge_id ? "连线 " + d.edge_id : "群星系统";
  const hint = d.field === "model" && d.reason === "invalid reference" ? "请核对已保存目录中的实例与模型键"
    : d.field === "model" && d.reason === "invalid value" ? "请核对模板固定绑定，或清除节点模型" : issues[d.reason];
  return `${where} · ${d.field} · ${hint}`;
}

const codes = new Set<string>(workflowErrorCodes);

export function workflowProblem(error: unknown, render?: (d: WorkflowDiagnostic) => HTMLElement) {
  const failure = error as BridgeError | undefined;
  const code = failure && codes.has(failure.code) ? failure.code : "command_failed";
  const message = code === "workflow_conflict" || code === "not_found" ? "版本已变化或不再生效，请刷新目录后重选。"
    : code === "protocol_error" ? "无法核实返回的群星系统数据，请刷新目录后重选。"
    : code === "invalid_workspace" ? "请核对工作区路径。"
    : code === "workflow_invalid" ? "群星系统无效，可切换到具体层查看可读取的声明。"
    : "操作失败，请核对群星系统和连接后重试。";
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
  supported: "支持本节点",
  parent_call_required: "待实际父调用确认",
  worktree_check_required: "待核验独立检出",
  human_approval_required: "需人工审批",
  ...workflowBlockedReasons,
};

export function workflowReport(result: WorkflowPreflightResult, locate: (target: WorkflowLocation) => boolean) {
  const report = element("section", "", "workflow-report");
  const basis = result.basis === "running" ? "新会话已加载" : "新会话预览，启动时重新核对";
  report.append(element("h3", `逐节点预检 · ${basis}`));
  const states = { allowed: "允许", conditional: "有条件", blocked: "已拒绝" };
  for (const { node_id, driver, state, reason } of result.nodes) {
    const button = element("button", "", "quiet");
    button.dataset.state = state;
    button.append(element("strong", states[state]), element("code", node_id), element("span", driver ? "后端 " + driver : "—"),
      element("span", `${modelHint(reason) || reasons[reason]}（${reason}）`));
    button.title = "定位节点 " + node_id;
    button.onclick = () => locate(reason === "profile_conflict" ? { node_id, field: "profile_ref" } : { node_id });
    report.append(button);
  }
  return report;
}
