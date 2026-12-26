package tui

import (
	"context"
	"fmt"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// An admission is the execution identity. The task ID alone survives
// retries and even a change of supervising turn.
func (q inspectQuery) history(ctx context.Context, c *coreclient.Client, workspace string, v coreclient.WorkflowSnapshot) (inspectPage, error) {
	req := localipc.TaskHistoryParams{Workspace: workspace, TreeID: v.TreeID, HeadSeq: q.head, TaskID: q.task, IncludePlanetFailure: q.task != v.TreeID}
	page := inspectPage{title: "历次执行", empty: "本页无匹配记录，可继续翻页"}
	if q.admission != 0 {
		req.AdmissionSeq = &q.admission
		req.AfterSeq = new(q.admission - 1)
		page.title = fmt.Sprintf("执行 #%d", q.admission)
	}
	if q.before {
		req.BeforeSeq, req.AfterSeq = &q.offset, nil
	} else if q.offset != 0 {
		req.AfterSeq = &q.offset
	}
	res, err := c.TaskHistory(ctx, req)
	if err != nil {
		return inspectPage{}, err
	}
	h := res.TaskHistory
	page.first, page.last = h.NextBeforeSeq, h.NextAfterSeq
	for _, r := range h.Records {
		if q.admission != 0 && (r.RunID != q.run || r.AdmissionSeq != q.admission) {
			return inspectPage{}, localipc.Error{Code: "protocol_error"}
		}
		page.items = append(page.items, q.historyItem(r))
	}
	page.note = fmt.Sprintf("#%d–%d · U 核对所选轮的模型和用量", page.first, page.last)
	if !c.Negotiated().Allows(localipc.TurnUsage) {
		page.note = fmt.Sprintf("#%d–%d · 未获准读取模型用量", page.first, page.last)
	} else if q.admission != 0 {
		models, err := q.executionModels(ctx, c, workspace, v.TreeID)
		if err != nil {
			return inspectPage{}, err
		}
		page.details = append(page.details, models)
		page.note = fmt.Sprintf("#%d–%d · %s", page.first, page.last, models)
	}
	// Only the graph's matching invocation has port metadata. Older
	// attempts and human gates must not inherit a newer publication.
	if q.admission != 0 {
		for _, decl := range v.Items["graph"].Graph.Nodes {
			n := v.Items["node/"+decl.NodeID].Node
			if n.AttemptNo > 0 && n.TaskID == q.task && n.RunID == q.run && n.AdmissionSeq == q.admission {
				page.details = append(page.details, fmt.Sprintf("%s %s · 尝试 #%d", starsKind(decl.Kind), n.NodeID, n.AttemptNo))
				page.details = append(page.details, starVersionLines(v, n)...)
				break
			}
		}
	}
	return page, nil
}

func (q inspectQuery) executionModels(ctx context.Context, c *coreclient.Client, workspace, tree string) (string, error) {
	p := localipc.TurnUsageParams{Workspace: workspace, TreeID: tree, HeadSeq: q.head, RunID: q.run}
	var models []string
	for {
		r, err := c.TurnUsage(ctx, p)
		if err != nil {
			return "", err
		}
		t := r.TurnUsage
		for _, row := range t.Rows {
			if row.TaskID != q.task || row.AdmissionSeq != q.admission || row.Scope == "auxiliary" {
				continue
			}
			models = append(models, inspectModel(row))
		}
		if t.NextOffset == 0 || t.Rows[len(t.Rows)-1].AdmissionSeq > q.admission {
			break
		}
		p.Offset = t.NextOffset
	}
	if len(models) == 0 {
		return "未查到本次执行的模型记录", nil
	}
	return strings.Join(models, "\n"), nil
}

func (q inspectQuery) historyItem(r localipc.TaskHistoryRecord) inspectItem {
	kind := map[string]string{
		"run.started": "恒星开始", "run.finished": "恒星结束", "task.admitted": "行星准入", "task_start": "开始执行",
		"task_end": "执行结束", "task.state": "执行状态", "child.admitted": "进入子任务", "task.cancel_requested": "请求取消",
		"delta": "公开输出", "thinking": "过程", "assistant_end": "输出结束", localipc.SteerApplied: "已应用引导",
		localipc.CandidateSwitched: "候选切换", driver.ModelFallback: "模型回退",
	}[r.Type]
	it := inspectItem{run: r.RunID, admission: r.AdmissionSeq}
	if strings.HasPrefix(r.Type, "tool_") {
		kind = toolEventLabel(r.Type, r.Tool, r.ToolCallSeq, r.Seq)
	}
	if r.Steered {
		kind += " · 引导续轮"
	}
	if r.State != "" {
		kind += " · " + taskStateName(r.State)
	}
	if r.Reason != "" {
		kind += " · " + r.Reason
	}
	if r.Failure != nil {
		kind += " · " + r.Failure.Code
	}
	if r.PlanetFailure != nil {
		kind += " · " + inspectPlanetReason(r.PlanetFailure.Reason)
	}
	it.label = fmt.Sprintf("#%d %s · 执行 #%d", r.Seq, kind, r.AdmissionSeq)
	lines := []string{it.label}
	if r.Candidate != nil {
		lines = append(lines, CandidateText(r.Candidate))
	}
	if r.Input != nil {
		in := r.Input
		name := "用户输入"
		if in.Kind == "delegation" {
			name = "委派指令"
		}
		if in.State == "truncated" {
			name += "（归档已截断）"
		}
		switch in.State {
		case "withheld":
			lines = append(lines, name+"已隐藏")
		case "unrecorded":
			lines = append(lines, name+"未记录")
		default:
			if in.Text != "" {
				lines = append(lines, name, in.Text)
			} else {
				it.label += " · " + name + "分片"
				it.open = &inspectQuery{method: localipc.HistoryInputRead, run: r.RunID, task: q.task, admission: r.AdmissionSeq, bytes: in.Bytes, section: name}
			}
		}
	}
	if r.Child != nil {
		it.label = fmt.Sprintf("↳ 子任务 #%d · %s", r.Child.AdmissionSeq, r.Child.TaskID)
		it.open = &inspectQuery{method: localipc.TaskHistory, run: r.RunID, task: r.Child.TaskID, admission: r.Child.AdmissionSeq}
	}
	if f := r.Failure; f != nil {
		lines = append(lines, strings.TrimSpace(f.Source+" · "+f.Stage+" · "+f.Code+" "+f.RuntimeReason+" "+f.Check))
		if f.HTTPStatus != 0 {
			lines = append(lines, fmt.Sprintf("HTTP %d", f.HTTPStatus))
		}
		if f.ExitCode != nil {
			lines = append(lines, fmt.Sprintf("退出码 %d", *f.ExitCode))
		}
		if f.RPCCode != nil {
			lines = append(lines, fmt.Sprintf("RPC %d", *f.RPCCode))
		}
		if f.RetryAfterSeconds > 0 {
			lines = append(lines, fmt.Sprintf("建议等待 %d 秒", f.RetryAfterSeconds))
		}
		if f.Code == "response_invalid" && r.PlanetFailure == nil {
			lines = append(lines, "没有明确截断记录，请核对输出上限和交付端口")
		}
	}
	if f := r.PlanetFailure; f != nil {
		if f.CallSeq > 0 {
			lines = append(lines, fmt.Sprintf("模型调用 #%d", f.CallSeq))
		}
		if f.Reason == string(driver.OutputTruncated) {
			limit := "未知"
			if f.MaxOutputTokens > 0 {
				limit = fmt.Sprint(f.MaxOutputTokens)
			}
			lines = append(lines, fmt.Sprintf("输出上限 %s · 输出 %s · 其中推理 %s tokens", limit, inspectCount(f.OutputTokens), inspectCount(f.ReasoningTokens)))
		}
		if f.CheckToolEffects {
			lines = append(lines, "请先核实工具实际效果和文件改动，避免重复执行")
		}
	}
	if r.Text != "" && !hideToolText(r.Type, r.Tool) {
		lines = append(lines, r.Text)
	}
	lines = append(lines, r.At, "轮次 "+r.RunID, "任务 "+q.task)
	it.body = strings.Join(lines, "\n")
	return it
}

func inspectPlanetReason(reason string) string {
	switch reason {
	case string(driver.OutputTruncated):
		return "输出截断"
	case string(driver.TaskBudgetExceeded):
		return "执行预算耗尽"
	case "workflow_output_invalid":
		return "交付格式不符"
	}
	return reason
}

func (q inspectQuery) input(ctx context.Context, c *coreclient.Client, workspace, tree string) (inspectPage, error) {
	req := localipc.HistoryInputReadParams{Workspace: workspace, TreeID: tree, RunID: q.run, TaskID: q.task, AdmissionSeq: q.admission, HeadSeq: q.head, Offset: int(q.offset)}
	r, err := c.HistoryInputRead(ctx, req)
	if err != nil {
		return inspectPage{}, err
	}
	if r.NextOffset > q.bytes || r.EOF != (r.NextOffset == q.bytes) {
		return inspectPage{}, localipc.Error{Code: "protocol_error"}
	}
	p := inspectPage{title: q.section, full: true, note: fmt.Sprintf("字节 %d–%d / %d", q.offset+1, r.NextOffset, q.bytes)}
	if !r.EOF {
		p.next = int64(r.NextOffset)
	}
	p.items = []inspectItem{{body: fmt.Sprintf("执行 #%d · %s\n%s", q.admission, q.section, r.Text)}}
	return p, nil
}

var inspectSections = []struct{ key, name string }{
	{"requirements", "用户要求"}, {"progress", "进度 · 行星交付与验收依据"}, {"plan", "计划"}, {"notes", "笔记"}, {"data", "重要数据"}, {"overview", "总览"},
}

func inspectSection(section string, reverse bool) string {
	for i, s := range inspectSections {
		if s.key == section {
			if reverse {
				i += len(inspectSections) - 2
			}
			return inspectSections[(i+1)%len(inspectSections)].key
		}
	}
	return "requirements"
}

func (q inspectQuery) notebook(ctx context.Context, c *coreclient.Client, workspace, tree string) (inspectPage, error) {
	req := localipc.ReadTaskNotebookParams{Workspace: workspace, TreeID: tree, HeadSeq: q.head, Section: q.section, Offset: int(q.offset)}
	result, err := c.ReadTaskNotebook(ctx, req)
	if err != nil {
		return inspectPage{}, err
	}
	b := result.TaskNotebook
	p := inspectPage{next: int64(b.NextOffset), empty: "此分区暂无可见记录，Tab 切换分区"}
	for _, s := range inspectSections {
		if s.key == b.Section {
			p.title = s.name
		}
	}
	p.note = fmt.Sprintf("任务记录 · 版本 %d · 偏移 %d · 只读，不代表签收", b.Version, b.Offset)
	kinds := map[string]string{"input": "用户输入", "steer": "引导", "supplement": "补充要求", "decision": "用户决策", "run": "轮次", "tool": "工具", "child": "子任务", "node": "节点", "acceptance": "验收结果", "report": "行星交付", "followup": "只读补查", "decision_request": "决策请求", "plan": "计划", "notes": "笔记", "data": "重要数据"}
	for _, i := range b.Items {
		label := fmt.Sprintf("#%d %s · %s · 版本 %d", i.Seq, kinds[i.Kind], i.Author, i.Version)
		p.items = append(p.items, inspectItem{label: label + " · " + starText(i.Text), body: label + "\n" + i.Text})
	}
	return p, nil
}
