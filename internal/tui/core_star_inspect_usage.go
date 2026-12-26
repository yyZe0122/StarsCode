package tui

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (q inspectQuery) turns(ctx context.Context, c *coreclient.Client, workspace, tree string) (inspectPage, error) {
	req := localipc.RootTurnsParams{Workspace: workspace, TreeID: tree, HeadSeq: q.head}
	if q.offset != 0 {
		req.BeforeStartSeq = &q.offset
	}
	r, err := c.RootTurns(ctx, req)
	if err != nil {
		return inspectPage{}, err
	}
	p := inspectPage{title: q.lang.text("选择轮次 · 用量", "Choose turn · Usage"), next: r.RootTurns.NextBeforeStartSeq, empty: q.lang.text("没有可查轮次", "No turns available")}
	if q.section == localipc.TurnDiff {
		p.title = q.lang.text("选择轮次 · 检查点差异", "Choose turn · Checkpoint diff")
	}
	for _, t := range slices.Backward(r.RootTurns.Turns) {
		label := fmt.Sprintf("#%d %s · %s · %s", t.StartSeq, q.lang.taskStateName(t.State), t.StartedAt, t.RunID)
		p.items = append(p.items, inspectItem{label: label, open: &inspectQuery{method: q.section, run: t.RunID, admission: t.StartSeq}})
	}
	return p, nil
}

func inspectCount(value *int64) string {
	if value == nil {
		return "未知"
	}
	return strconv.FormatInt(*value, 10)
}

func inspectModel(r localipc.TurnUsageRow) string {
	if k := r.Call; k != nil {
		return fmt.Sprintf("调用模型 %s/%s · %s · 首次调用 #%d", k.ProviderID, k.ModelID, k.Purpose, r.FirstCallSeq)
	}
	if r.StartSeq == 0 {
		return "已准入，未启动"
	}
	return "已启动，无调用记录"
}

func inspectSelection(s localipc.TurnUsageSelection) string {
	text := "选择 " + s.ModelRef + " · " + s.Driver + " · " + s.Role
	if s.Effort != "" {
		text += " · 强度 " + s.Effort
	}
	return text
}

func inspectMeter(s localipc.TurnUsageSummary) string {
	var lines []string
	lines = append(lines, fmt.Sprintf("调用 %d · 用量上报 %d/%d · 输入未拆分 %d", s.Calls, s.UsageReportedCalls, s.Calls, s.UnsplitPromptCalls))
	for _, t := range []struct {
		name  string
		value *int64
		calls int64
	}{
		{"总量", s.TotalTokens, s.TotalTokensCalls}, {"非缓存输入", s.UncachedInputTokens, s.UncachedInputTokensCalls},
		{"缓存读", s.CacheReadTokens, s.CacheReadTokensCalls}, {"缓存写", s.CacheWriteTokens, s.CacheWriteTokensCalls},
		{"输出", s.OutputTokens, s.OutputTokensCalls}, {"其中推理", s.ReasoningTokens, s.ReasoningTokensCalls},
	} {
		lines = append(lines, fmt.Sprintf("%s %s tokens · 有值 %d/%d", t.name, inspectCount(t.value), t.calls, s.Calls))
	}
	rate := "未知"
	if s.CacheSampleDenominatorTokens > 0 {
		rate = fmt.Sprintf("%.2f%% (%d/%d)", 100*float64(s.CacheSampleReadTokens)/float64(s.CacheSampleDenominatorTokens), s.CacheSampleReadTokens, s.CacheSampleDenominatorTokens)
	}
	lines = append(lines, fmt.Sprintf("缓存样本 %d/%d · 命中 %s", s.CacheSampleCalls, s.Calls, rate))
	var costs []string
	for _, unit := range slices.Sorted(maps.Keys(s.CostsMicros)) {
		costs = append(costs, unit+" "+s.CostsMicros[unit])
	}
	if len(costs) == 0 {
		costs = append(costs, "未知")
	}
	lines = append(lines, fmt.Sprintf("上报费用（百万分之一）%s · %d/%d", strings.Join(costs, "、"), s.ReportedCostCalls, s.Calls),
		fmt.Sprintf("估算费用（百万分之一美元）%s · %d/%d", inspectCount(s.EstimatedUSDMicros), s.EstimatedCostCalls, s.Calls))
	return strings.Join(lines, "\n")
}

func inspectBudget(v coreclient.WorkflowSnapshot) string {
	st, g := v.Items["state"].State, v.Items["graph"].Graph
	lines := []string{
		fmt.Sprintf("实例额度 · 已用 %d · 剩余 %d · 其中只读补查 %d", st.TotalAttempts, st.RemainingAttempts, st.FollowupAttempts),
		fmt.Sprintf("冻结上限 · 尝试 %d · 默认重试 %d · 每边返工 %d", g.Limits.MaxTotalAttempts, g.Limits.DefaultNodeRetries, g.Limits.MaxReworksPerEdge),
	}
	for _, n := range g.Nodes {
		state := v.Items["node/"+n.NodeID].Node
		if n.Kind == workflow.Planet {
			lines = append(lines, fmt.Sprintf("%s · 尝试 %d · 重试已用 %d · 剩余 %d", n.NodeID, state.AttemptNo, state.Retries, state.RemainingRetries))
		}
	}
	for _, e := range g.Edges {
		if e.Kind == workflow.Rework {
			r := v.Items["edge/"+e.EdgeID].Edge
			lines = append(lines, fmt.Sprintf("%s → %s · 返工已用 %d · 剩余 %d", e.From, e.To, r.Reworks, r.RemainingReworks))
		}
	}
	return strings.Join(lines, "\n")
}

func (q inspectQuery) usage(ctx context.Context, c *coreclient.Client, workspace string, v coreclient.WorkflowSnapshot) (inspectPage, error) {
	req := localipc.TurnUsageParams{Workspace: workspace, TreeID: v.TreeID, RunID: q.run, HeadSeq: q.head, Offset: q.offset}
	result, err := c.TurnUsage(ctx, req)
	if err != nil {
		return inspectPage{}, err
	}
	t := result.TurnUsage
	if q.admission != 0 && t.StartSeq != q.admission {
		return inspectPage{}, localipc.Error{Code: "protocol_error"}
	}
	p := inspectPage{title: fmt.Sprintf("逐轮用量 · #%d %s", t.StartSeq, taskStateName(t.State)), next: t.NextOffset, note: "调用记录与所选引用分列，未上报的用量为未知"}
	summary := fmt.Sprintf("整轮汇总 · %s tokens · 上报 %d/%d 次", inspectCount(t.Summary.TotalTokens), t.Summary.UsageReportedCalls, t.Summary.Calls)
	p.items = append(p.items, inspectItem{label: summary, body: summary + "\n轮次 " + q.run + "\n" + inspectSelection(t.Selection) + "\n" + inspectMeter(t.Summary)})
	budget := inspectBudget(v)
	p.items = append(p.items, inspectItem{label: strings.SplitN(budget, "\n", 2)[0], body: budget})
	for i, r := range t.Rows {
		scope := "行星"
		if r.TaskID == t.TreeID {
			scope = "恒星"
		}
		if r.Scope == "auxiliary" {
			scope = "辅助"
		}
		label := fmt.Sprintf("%d %s #%d · %s", t.Offset+int64(i)+1, scope, r.AdmissionSeq, inspectModel(r))
		lines := []string{label, "轮次 " + t.RunID, "任务 " + r.TaskID}
		if r.ParentTaskID != "" {
			lines = append(lines, fmt.Sprintf("父任务 %s · 执行 #%d", r.ParentTaskID, r.ParentAdmissionSeq))
		}
		if r.StartSeq != 0 {
			lines = append(lines, fmt.Sprintf("尝试起始 #%d", r.StartSeq))
		}
		if r.Selection != nil {
			lines = append(lines, inspectSelection(*r.Selection))
		}
		if r.Call != nil {
			lines = append(lines, "调用引用 "+r.Call.ModelRef)
		}
		lines = append(lines, inspectMeter(r.Summary))
		p.items = append(p.items, inspectItem{label: label, body: strings.Join(lines, "\n")})
	}
	return p, nil
}
