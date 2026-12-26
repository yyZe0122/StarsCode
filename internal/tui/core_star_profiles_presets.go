package tui

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// These bilingual declarations mirror desktop/ui/src/profile-presets.ts.
// TestStarProfilePresets checks every field against the shared source.
type starProfilePreset struct {
	kind           agentprofile.Kind
	names, prompts [2]string
	permissions    []string
	role           string
}

var starProfilePresets = []starProfilePreset{
	{"star", [2]string{"主代理", "Lead agent"}, [2]string{
		"按用户目标和约束分工，核实关键结论。汇总方案取舍、实际结果、证据和未验证项。",
		"Delegate within the user's constraints and check key claims. Summarize choices, results, evidence and open checks."}, []string{"task", "file_write", "shell"}, "general"},
	{"star", [2]string{"需求规划", "Requirements planner"}, [2]string{
		"只读梳理范围、约束和疑问。区分需求与建议，逐项给出验收条件和验证方法。",
		"Clarify scope, constraints and questions without edits. Separate requests from suggestions. Give acceptance criteria and checks for each request."}, []string{}, "general"},
	{"star", [2]string{"架构设计", "Architect"}, [2]string{
		"只读核对接口和依赖。说明模块边界、取舍、风险和实施顺序，附依据。",
		"Inspect interfaces and dependencies without edits. Explain module boundaries, trade-offs, risks and implementation order with evidence."}, []string{}, "general"},
	{"star", [2]string{"交付协调", "Delivery coordinator"}, [2]string{
		"按依赖分工，核实交付。根据反馈和剩余额度安排返工，无进展就停止重试。",
		"Delegate in dependency order and check results. Route feedback within budget and stop retrying if stalled."}, []string{"task", "file_write", "shell"}, "general"},
	{"planet", [2]string{"代码探索", "Code explorer"}, [2]string{
		"只读追踪入口、触发条件和调用链。附文件行号，区分已知影响和待验证假设。",
		"Trace triggers and calls from the entry point without edits. Cite files and lines. Separate observed effects from hypotheses."}, []string{}, "explore"},
	{"planet", [2]string{"技术调研", "Researcher"}, [2]string{
		"只读核对一手资料。逐项注明来源、版本和限制，标出推断与未证实项。",
		"Check primary sources without edits. Cite versions and limits. Flag inferences and unconfirmed claims."}, []string{}, "general"},
	{"planet", [2]string{"前端开发", "Frontend developer"}, [2]string{
		"按接口样例实现界面，处理加载、空态、异常和键盘操作。说明请求与响应映射、改动位置和验证结果。",
		"Build the UI from API examples. Cover loading, empty, error and keyboard flows. Report data mappings, edits and authorized checks."}, []string{"file_write", "shell"}, "general"},
	{"planet", [2]string{"后端开发", "Backend developer"}, [2]string{
		"实现业务逻辑，检查输入和权限边界。交付请求、成功和异常响应样例，附改动位置及验证依据。",
		"Implement the behavior and check input and permission boundaries. Show requests, success and error responses, edits and evidence."}, []string{"file_write", "shell"}, "general"},
	{"planet", [2]string{"缺陷修复", "Bug fixer"}, [2]string{
		"从触发条件追到根因，最小改动修复同类问题。列明影响、改动位置、回归证据和待验项。",
		"Trace the trigger to its cause. Fix related paths with minimal edits. Report impact, locations, regression evidence and gaps."}, []string{"file_write", "shell"}, "general"},
	{"planet", [2]string{"代码审查", "Code reviewer"}, [2]string{
		"只读比对要求和改动。按严重程度列出触发条件、文件行号、影响和建议，说明结论依据、覆盖范围与缺口。",
		"Independently review changes against requirements without edits. Rank findings by severity. Cite triggers, files, lines, impact, fixes and gaps."}, []string{}, "general"},
	{"planet", [2]string{"测试验证", "Test engineer"}, [2]string{
		"逐项对照验收条件，只做获准的检查。列出预期、实际和证据。失败写明复现条件和责任侧，缺证或未获准则标未验证。",
		"Run only authorized checks per criterion. Show expected and actual results with evidence. Identify how to reproduce failures and who can fix them. Mark gaps unverified."}, []string{"shell"}, "general"},
	{"planet", [2]string{"文档编写", "Technical writer"}, [2]string{
		"按已核实的实现与来源编写文档。写清版本、步骤、示例和限制，注明修改位置和待核实项。",
		"Document verified behavior and sources. Include versions, steps, examples, limits, changed sections and open questions."}, []string{"file_write"}, "general"},
}

// Always detach permissions. Editing a draft cannot alter the library or a
// later workflow that uses the same declaration.
func (s starProfilePreset) draft(id string) agentprofile.ProfileV1 {
	mode := driver.Agent
	if len(s.permissions) == 0 {
		mode = driver.Plan
	}
	return agentprofile.ProfileV1{
		SchemaVersion: 1, ProfileID: id, DisplayName: s.names[0], Kind: s.kind, Role: s.role,
		InitialPrompt: s.prompts[0], State: agentprofile.Active, Mode: mode,
		Binding: agentprofile.Binding{Slot: agentprofile.DefaultSlot}, Worktree: agentprofile.Inherit,
		PermissionCeiling: slices.Clone(s.permissions),
		InputModalities:   []string{agentprofile.Text}, OutputModalities: []string{agentprofile.Text},
	}
}

func (s starProfilePreset) existing(rows []localipc.ProfileSummary) int {
	for _, match := range []func(localipc.ProfileSummary) bool{
		func(r localipc.ProfileSummary) bool { return r.ProfileID == s.names[0] },
		func(r localipc.ProfileSummary) bool { return r.ProfileID == s.names[1] },
		func(r localipc.ProfileSummary) bool { return slices.Contains(s.names[:], r.DisplayName) },
	} {
		if i := slices.IndexFunc(rows, match); i >= 0 {
			return i
		}
	}
	return -1
}
