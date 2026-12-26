package tui

import (
	"slices"
	"strconv"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Source: desktop/ui/src/workflow-presets.ts. TestStarChainDesktopPresets
// compares the declarations and the resulting graphs offline.
type chainPreset struct {
	key, name, purpose string
	focus              [2]string
	path               []string
	returns            [][2]string
}

var chainPresets = []chainPreset{
	{"quick", "快速定位", "追踪调用链，定位关键文件和问题线索。", [2]string{"从入口和触发条件追踪调用，给出证据和验证假设的下一步。", "trace calls from the entry point and trigger. Cite evidence and how to check hypotheses."}, []string{"findings"}, nil},
	{"review", "独立审查", "先梳理代码，再由独立审查者列出风险。", [2]string{"将探索依据交独立审查。发现阻断问题也正常交付分级报告，保留未通过结论。无回边，不发结构化退回指令。", "pass findings to independent review. Deliver a severity-ranked report even for blocking findings. Keep failures visible. There is no rework edge. Do not issue a rework order."}, []string{"findings", "review"}, nil},
	{"fix", "缺陷修复", "从定位原因到修复和验证，可按验证结果返工。", [2]string{"核对根因、同类影响和回归证据。验证退回修复时附触发条件。", "check the root cause, related paths and regression evidence. Give the fixer reproduction steps on return."}, []string{"findings", "fix", "verification"}, [][2]string{{"verification", "fix"}}},
	{"delivery", "完整开发", "完成探索、开发、独立审查和验证。", [2]string{"按验收条件传递实现位置、改动和审查证据。审查或验证退回开发后，复核新版并列出待验项。", "trace each criterion to changes and review evidence. Return requested fixes to development. Recheck revisions and list outstanding checks."}, []string{"findings", "implementation", "review", "verification"}, [][2]string{{"review", "implementation"}, {"verification", "implementation"}}},
	{"fullstack", "前后端联调", "按接口衔接后端与前端，再验证整体行为。", [2]string{"传递接口样例和异常约定。按复现证据区分后端响应与前端处理，指明返工对象和预期。", "pass interface examples and error cases forward. Compare backend responses with frontend handling. Give the responsible side a reproduction and expected result."}, []string{"backend", "frontend", "verification"}, [][2]string{{"verification", "backend"}, {"verification", "frontend"}}},
	{"docs", "调研与文档", "核对一手资料并编写文档，交由你验收。", [2]string{"将一手来源、适用版本和未证实项交给编写者。保留人工验收，退回后修订再审，禁止代替用户放行。", "give the writer primary sources, versions and unverified points. Resubmit revisions for human approval. Never approve for the user."}, []string{"research", "document", "approval"}, [][2]string{{"approval", "document"}}},
}

var chainStages = map[string]string{
	"findings": "代码探索", "review": "代码审查", "fix": "缺陷修复", "verification": "测试验证",
	"backend": "后端开发", "frontend": "前端开发", "research": "技术调研", "document": "文档编写",
}

var chainDeveloper = starProfilePreset{"planet", [2]string{"功能开发", "Feature developer"}, [2]string{
	"按验收条件实现功能，处理反馈并保留已有改动。逐项说明位置、取舍、验证依据和缺口。",
	"Implement the criteria, address feedback and preserve existing work. Map each criterion to edits, trade-offs, evidence and gaps."}, []string{"file_write", "shell"}, "general"}

var chainReader = starProfilePreset{"star", [2]string{"只读协调", "Read-only coordinator"}, [2]string{
	"只读分工，禁止修改。核实依据，无进展就停止重试。",
	"Coordinate read-only work. Make no changes. Check claims and stop stalled retries."}, []string{"task"}, "general"}

var chainSupervision = [2]string{
	"按图分派，禁止直接改文件。无路线请用户决定。逐项核对证据，列出缺口和失败。仅在本轮注册了 task_notebook 时用它处理新增要求，按需更新 plan、data、notes。记录不授权。",
	"Follow the graph. Never edit files directly. Ask the user if no route applies. Check evidence for each requirement. Report gaps and failures. Use task_notebook only when registered this turn. Address new requirements and update plan, data and notes as needed. Records grant no authority.",
}

func chainRole(name string) starProfilePreset {
	return starProfilePresets[slices.IndexFunc(starProfilePresets, func(r starProfilePreset) bool { return r.names[0] == name })]
}

func (t chainPreset) specs() []starProfilePreset {
	roles := []starProfilePreset{chainReader}
	grants := []string{"task"}
	for _, id := range t.path {
		if id == "approval" {
			continue
		}
		r := chainDeveloper
		if id != "implementation" {
			r = chainRole(chainStages[id])
		}
		roles = append(roles, r)
		for _, v := range r.permissions {
			if !slices.Contains(grants, v) {
				grants = append(grants, v)
			}
		}
	}
	if len(grants) > 1 {
		roles[0] = chainRole("交付协调")
	}
	star := &roles[0]
	star.permissions = grants
	star.prompts[0] += "监督星链时，" + t.focus[0] + chainSupervision[0]
	star.prompts[1] += " In this workflow, " + t.focus[1] + " " + chainSupervision[1]
	return roles
}

func (t chainPreset) profile(s starProfilePreset, id string) agentprofile.ProfileV1 {
	p := s.draft(id)
	if !slices.ContainsFunc(s.permissions, func(key string) bool { return key != "task" }) {
		p.Mode = driver.Plan
	}
	p.WorkflowPreset = t.key
	return p
}

// Names and provenance are descriptive. Only the exact duty, grants and
// bilingual instructions qualify for automatic reuse.
func (t chainPreset) exact(s starProfilePreset, p agentprofile.ProfileV1) bool {
	want := t.profile(s, p.ProfileID)
	return p.State == agentprofile.Active && p.Kind == s.kind && p.Role == s.role && p.Mode == want.Mode &&
		slices.Contains(s.prompts[:], p.InitialPrompt) && p.Worktree == agentprofile.Inherit &&
		slices.Equal(p.InputModalities, want.InputModalities) && slices.Equal(p.OutputModalities, want.OutputModalities) &&
		len(p.PermissionCeiling) == len(s.permissions) && p.Permissions() == want.Permissions()
}

func chainID(name string, occupied map[string]bool) string {
	id := name
	for i := 2; occupied[id]; i++ {
		id = name + "-" + strconv.Itoa(i)
	}
	return id
}

func (t chainPreset) graph(id, name string, refs []driver.ProfileRef) workflow.WorkflowV1 {
	w := workflow.WorkflowV1{SchemaVersion: 1, WorkflowID: id, DisplayName: name, State: workflow.Active, WorkflowPreset: t.key,
		Nodes:       []workflow.Node{{NodeID: "coordinator", Kind: workflow.Star, ProfileRef: &refs[0]}},
		TerminalIDs: []string{t.path[len(t.path)-1]}, Limits: workflow.Limits{DefaultNodeRetries: 2, MaxTotalAttempts: 128}}
	if len(t.returns) > 0 {
		w.Limits.MaxReworksPerEdge = 4
	}
	port := func(id string) workflow.Port { return workflow.Port{PortID: id, TypeID: id, Modality: "text"} }
	for i, stage := range t.path {
		n := workflow.Node{NodeID: stage, Kind: workflow.HumanGate, Required: new(true)}
		if stage != "approval" {
			n.Kind, n.ProfileRef, n.Outputs = workflow.Planet, &refs[i+1], []workflow.Port{port(stage)}
		}
		w.Nodes = append(w.Nodes, n)
		if n.Kind == workflow.Planet {
			// The editor shares summary fan-out logic but uses neutral edge IDs.
			graphSummary(&w, 0, i+1)
			suffix := ""
			if i > 0 {
				suffix = "-" + strconv.Itoa(i+1)
			}
			w.Edges[len(w.Edges)-2].EdgeID = "delegate" + suffix
			w.Edges[len(w.Edges)-1].EdgeID = "task_summary" + suffix
		}
		if i > 0 {
			from := t.path[i-1]
			w.Nodes[i+1].Inputs = append(w.Nodes[i+1].Inputs, port(from))
			w.Edges = append(w.Edges, workflow.Edge{EdgeID: "deliver_" + from, Kind: workflow.Artifact, From: from, To: stage, InputPort: from, OutputPort: from})
		}
	}
	for _, edge := range t.returns {
		w.Edges = append(w.Edges, workflow.Edge{EdgeID: edge[0] + "_to_" + edge[1], Kind: workflow.Rework, From: edge[0], To: edge[1], On: workflow.ChangesRequested, MaxReworks: 2})
	}
	return w
}

func chainRef(v localipc.WorkflowGetResult) workflow.Ref {
	return workflow.Ref{Scope: v.Scope, WorkflowID: v.Workflow.WorkflowID, Revision: v.Revision}
}

func (t chainPreset) match(v localipc.WorkflowGetResult) []driver.ProfileRef {
	g := v.Workflow
	if v.Diagnostic != nil || g.State != workflow.Active || len(g.Nodes) != 1+len(t.path) {
		return nil
	}
	var refs []driver.ProfileRef
	for _, id := range append([]string{"coordinator"}, t.path...) {
		if id == "approval" {
			continue
		}
		i := graphNodeIndex(g, id)
		if i < 0 || g.Nodes[i].ProfileRef == nil {
			return nil
		}
		ref := *g.Nodes[i].ProfileRef
		if !slices.Contains(graphLayers(v.Scope), ref.Scope) {
			return nil
		}
		refs = append(refs, ref)
	}
	want := t.graph(g.WorkflowID, g.DisplayName, refs)
	want.WorkflowPreset = g.WorkflowPreset
	// The Core revision includes normalized ports, layout, models and budgets.
	ref, err := want.Ref(v.Scope)
	if err != nil || ref != chainRef(v) {
		return nil
	}
	return refs
}
