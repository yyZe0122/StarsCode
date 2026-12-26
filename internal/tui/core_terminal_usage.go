package tui

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Turn records have a fixed head. ModelUsage pages are independent subtotals
// over a cursor through routing calls and trees, without a global watermark.
type terminalUsage struct {
	inspectQuery
	previous   []int64
	turnList   *terminalUsage
	focus      int
	local      bool
	model      localipc.ModelUsageParams
	after      []string
	next       string
	nextOffset int64
	screen     terminalScreen
}

func (p *terminalPanel) openUsage(m *coreModel, mode string) tea.Cmd {
	u := terminalUsage{inspectQuery: inspectQuery{head: m.root.HeadSeq, run: m.root.RunID, admission: m.root.StartSeq}}
	if mode == "usage" && p.mode == "usage" && p.usage.turnList != nil {
		u.run, u.admission, u.turnList = p.usage.run, p.usage.admission, p.usage.turnList
	}
	if mode == "models" {
		u.head = 0
		u.model.Limit = localipc.WorkspaceIndexLimit
		if p.mode == "models" {
			u.local = p.usage.local
		}
	}
	return p.readUsage(m, mode, u)
}

func (p *terminalPanel) usageKey(m *coreModel, key string) tea.Cmd {
	u := p.usage
	switch key {
	case "tab":
		if p.mode != "models" {
			return p.openUsage(m, "models")
		}
		if m.root.RunID == "" {
			p.note = p.lang.text("打开普通会话后可查逐轮用量", "Open a chat to see usage by turn.")
			return nil
		}
		return p.openUsage(m, "usage")
	case "t":
		if m.root.TreeID != "" {
			return p.openUsage(m, "turns")
		}
	case "enter":
		if p.focus >= len(u.screen.rows) {
			return nil
		}
		if q := u.screen.rows[p.focus].open; q != nil && p.mode == "turns" {
			u.focus, u.screen = p.focus, terminalScreen{}
			return p.readUsage(m, "usage", terminalUsage{inspectQuery: inspectQuery{head: u.head, run: q.run, admission: q.admission}, turnList: &u})
		}
		p.detail, p.scroll = true, 0
	case "w":
		if p.mode == "models" {
			u = terminalUsage{local: !u.local, model: localipc.ModelUsageParams{Limit: localipc.WorkspaceIndexLimit}}
			return p.readUsage(m, "models", u)
		}
	case "[", "]":
		u.focus = 0
		if p.mode == "models" {
			if key == "]" && u.next != "" {
				u.after = append(u.after, u.model.AfterID)
				u.model.AfterID = u.next
			} else if n := len(u.after); key == "[" && n > 0 {
				u.model.AfterID, u.after = u.after[n-1], u.after[:n-1]
			} else {
				return nil
			}
		} else if key == "]" && u.nextOffset != 0 {
			u.previous = append(u.previous, u.offset)
			u.offset = u.nextOffset
		} else if n := len(u.previous); key == "[" && n > 0 {
			u.offset, u.previous = u.previous[n-1], u.previous[:n-1]
		} else {
			return nil
		}
		return p.readUsage(m, p.mode, u)
	}
	return nil
}

func (p *terminalPanel) readUsage(m *coreModel, mode string, u terminalUsage) tea.Cmd {
	tr := p.lang.text
	target, lang := p.target, p.lang
	u.lang = lang
	u.screen, u.next, u.nextOffset = terminalScreen{}, "", 0
	p.mode, p.focus, p.usage = mode, 0, u
	return p.start(m, tr("读取本机用量", "Loading local usage"), func(ctx context.Context, c *coreclient.Client) terminalMsg {
		var err error
		switch mode {
		case "turns":
			var page inspectPage
			page, err = u.inspectQuery.turns(ctx, c, target.workspace, target.turn.TreeID)
			u.screen = terminalScreen{title: tr("选择轮次", "Select turn"), rows: page.items, empty: page.empty}
			u.nextOffset = page.next
		case "usage":
			var result localipc.TurnUsageResult
			result, err = c.TurnUsage(ctx, localipc.TurnUsageParams{Workspace: target.workspace, TreeID: target.turn.TreeID, RunID: u.run, HeadSeq: u.head, Offset: u.offset})
			if err == nil {
				t := result.TurnUsage
				if u.admission != 0 && t.StartSeq != u.admission {
					return terminalMsg{problem: tr("轮次起始不符，请重新选择", "Turn start changed. Select again.")}
				}
				u.admission = t.StartSeq
				u.screen, u.nextOffset = lang.terminalTurnScreen(t), t.NextOffset
			}
		case "models":
			if u.local && u.model.WorkspaceID == "" {
				if !c.Negotiated().Allows(localipc.ListWorkspaces) {
					return terminalMsg{problem: tr("未获工作区索引权限", "Workspace index access denied.")}
				}
				index, e := terminalIndex(ctx, c)
				if e != nil {
					return terminalMsg{problem: tr("无法读取工作区索引", "Cannot read the workspace index.")}
				}
				for _, w := range index.Workspaces {
					if sameStarsPath(w.Workspace, target.workspace) {
						if u.model.WorkspaceID != "" {
							return terminalMsg{problem: tr("工作区身份不唯一，请重新核对", "Ambiguous workspace identity. Check again.")}
						}
						u.model.WorkspaceID = w.WorkspaceKey
					}
				}
				if u.model.WorkspaceID == "" {
					return terminalMsg{problem: tr("索引中没有当前目录，按 W 查看全部项目", "Current directory is not indexed. W shows all projects.")}
				}
			}
			var page localipc.ModelUsagePage
			page, err = c.ModelUsage(ctx, u.model)
			if err == nil {
				u.next = page.NextAfterID
				u.screen = lang.terminalModelScreen(page, u.model.WorkspaceID != "")
			}
		}
		if err != nil {
			return terminalMsg{problem: tr("用量读取失败，请核对会话、授权和分页范围，按 R 从首页重读", "Usage unavailable. R reloads from page one. Check session, permissions and page range.")}
		}
		return terminalMsg{apply: func(p *terminalPanel, _ *coreModel) tea.Cmd {
			p.usage = u
			p.focus = max(0, min(u.focus, len(u.screen.rows)-1))
			return nil
		}}
	})
}

func (p *terminalPanel) usageScreen() terminalScreen {
	tr := p.lang.text
	u := p.usage
	s := u.screen
	if p.mode == "models" {
		s.title = fmt.Sprintf(tr("模型与缓存 · 第 %d 页 · 仅本页", "Models and cache · Page %d only"), len(u.after)+1)
		s.hints = tr("Enter 详情  W 当前/全部项目  Tab 逐轮  [ ] 翻页  R 重读", "Enter details  W current/all  Tab turns  [ ] page  R reload")
		if u.next != "" {
			s.title += tr(" · ] 续读", " · ] more")
		}
	} else {
		s.title = cmp.Or(s.title, tr("逐轮用量", "Usage by turn"))
		s.scope = fmt.Sprintf(tr("截至 #%d · 第 %d 页", "Through #%d · Page %d"), u.head, len(u.previous)+1)
		if u.nextOffset != 0 {
			s.scope += tr(" · ] 续读", " · ] more")
		}
		if p.mode == "usage" {
			s.scope += fmt.Sprintf(tr(" · 跳过 %d 条，汇总覆盖整轮", " · Skipped %d entries. Summary covers the full turn."), u.offset)
		}
		s.hints = tr("Enter 查看  T 选择轮次  Tab 模型  [ ] 翻页  R 重读", "Enter view  T select turn  Tab models  [ ] page  R reload")
	}
	return s
}

func (l uiLanguage) terminalCount(value *int64) string {
	if value == nil {
		return l.text("未知", "Unknown")
	}
	return inspectCount(value)
}

func (l uiLanguage) terminalModel(r localipc.TurnUsageRow) string {
	if !l {
		return inspectModel(r)
	}
	if k := r.Call; k != nil {
		return fmt.Sprintf("Called %s/%s · %s · First call #%d", k.ProviderID, k.ModelID, k.Purpose, r.FirstCallSeq)
	}
	if r.StartSeq == 0 {
		return "Admitted, not started"
	}
	return "Started, no calls recorded"
}

func (l uiLanguage) terminalSelection(s localipc.TurnUsageSelection) string {
	if !l {
		return inspectSelection(s)
	}
	text := "Selected " + s.ModelRef + " · " + s.Driver + " · " + s.Role
	if s.Effort != "" {
		text += " · Effort " + s.Effort
	}
	return text
}

func (l uiLanguage) terminalCacheRate(read, total int64) string {
	if total > 0 {
		return fmt.Sprintf("%.2f%% (%d/%d)", 100*float64(read)/float64(total), read, total)
	}
	return l.text("未知", "Unknown")
}

func (l uiLanguage) terminalCosts(costs map[string]string) string {
	var amounts []string
	for _, unit := range slices.Sorted(maps.Keys(costs)) {
		amounts = append(amounts, unit+" "+costs[unit])
	}
	return cmp.Or(strings.Join(amounts, l.text("、", ", ")), l.text("未知", "Unknown"))
}

func (l uiLanguage) terminalMeter(s localipc.TurnUsageSummary) string {
	if s.ReportedCostCalls == 0 {
		s.ReportedCostCalls = int64(len(s.CostsMicros))
	}
	if !l {
		return inspectMeter(s)
	}
	lines := []string{fmt.Sprintf("Calls %d · Usage reported %d/%d · Unsplit input %d", s.Calls, s.UsageReportedCalls, s.Calls, s.UnsplitPromptCalls)}
	add := func(name string, tokens *int64, calls int64) {
		lines = append(lines, fmt.Sprintf("%s %s tokens · Reported %d/%d", name, l.terminalCount(tokens), calls, s.Calls))
	}
	add("Total", s.TotalTokens, s.TotalTokensCalls)
	add("Uncached input", s.UncachedInputTokens, s.UncachedInputTokensCalls)
	add("Cache reads", s.CacheReadTokens, s.CacheReadTokensCalls)
	add("Cache writes", s.CacheWriteTokens, s.CacheWriteTokensCalls)
	add("Output", s.OutputTokens, s.OutputTokensCalls)
	add("Reasoning (included in output)", s.ReasoningTokens, s.ReasoningTokensCalls)
	lines = append(lines,
		fmt.Sprintf("Cache samples %d/%d · Hit rate %s", s.CacheSampleCalls, s.Calls, l.terminalCacheRate(s.CacheSampleReadTokens, s.CacheSampleDenominatorTokens)),
		fmt.Sprintf("Reported cost (millionths) %s · %d/%d", l.terminalCosts(s.CostsMicros), s.ReportedCostCalls, s.Calls),
		fmt.Sprintf("Estimated cost (millionths of USD) %s · %d/%d", l.terminalCount(s.EstimatedUSDMicros), s.EstimatedCostCalls, s.Calls))
	return strings.Join(lines, "\n")
}

func (l uiLanguage) terminalTurnScreen(t localipc.TurnUsagePage) terminalScreen {
	tr := l.text
	s := terminalScreen{title: fmt.Sprintf(tr("逐轮用量 · #%d · %s", "Turn usage · #%d · %s"), t.StartSeq, l.taskStateName(t.State))}
	summary := fmt.Sprintf(tr("整轮 · 已报 %s tokens · 用量上报 %d/%d", "Full turn · %s tokens reported · Coverage %d/%d"), l.terminalCount(t.Summary.TotalTokens), t.Summary.UsageReportedCalls, t.Summary.Calls)
	s.rows = append(s.rows, inspectItem{label: summary, body: strings.Join([]string{
		summary, tr("轮次 ", "Turn ") + t.RunID, starText(l.terminalSelection(t.Selection)), l.terminalMeter(t.Summary),
		tr("只汇总已上报值。缺报为未知，推理已含在输出中。", "Only reported values count. Missing values are unknown. Output includes reasoning."),
	}, "\n")})
	for i, r := range t.Rows {
		scope := tr("子任务", "Subtask")
		if r.Scope == "auxiliary" {
			scope = tr("辅助", "Auxiliary")
		} else if r.TaskID == t.TreeID {
			scope = tr("主任务", "Main task")
		}
		label := fmt.Sprintf("%d %s #%d · %s", t.Offset+int64(i)+1, scope, r.AdmissionSeq, starText(l.terminalModel(r)))
		lines := []string{label, tr("任务 ", "Task ") + r.TaskID}
		if r.StartSeq != 0 {
			lines = append(lines, fmt.Sprintf(tr("尝试起始 #%d", "Attempt start #%d"), r.StartSeq))
		}
		if r.Selection != nil {
			lines = append(lines, starText(l.terminalSelection(*r.Selection)))
		}
		if r.Call != nil {
			lines = append(lines, tr("调用引用 ", "Call reference ")+starText(r.Call.ModelRef))
		}
		lines = append(lines, l.terminalMeter(r.Summary))
		s.rows = append(s.rows, inspectItem{label: label, body: strings.Join(lines, "\n")})
	}
	return s
}

func (l uiLanguage) terminalModelScreen(page localipc.ModelUsagePage, local bool) terminalScreen {
	tr := l.text
	scope := tr("全部项目", "All projects")
	if local {
		scope = tr("当前目录", "Current directory")
	}
	if page.Partial {
		scope = tr("记录不完整 · ", "Incomplete records · ") + scope
	}
	s := terminalScreen{scope: scope + tr(" · 全部日期，含群星与辅助调用", " · All dates, including workflows and auxiliary calls"), empty: tr("本页没有可用记录", "No records on this page")}
	for _, r := range page.ModelUsage {
		rate := l.terminalCacheRate(r.CacheSampleReadTokens, r.CacheSampleDenominatorTokens)
		label := fmt.Sprintf(tr("%s/%s · %s · 已报 %s tokens", "%s/%s · %s · %s tokens reported"), starText(r.ProviderID), starText(r.ModelID), r.Purpose, l.terminalCount(r.TotalTokens))
		lines := []string{label, s.scope + tr(" · 仅本页已报小计，缺报为未知", " · Reported subtotals for this page only. Missing values are unknown."), tr("调用引用 ", "Call reference ") + starText(r.ModelRef),
			fmt.Sprintf(tr("调用 %d · 上报 %d/%d · 缓存样本 %d/%d", "Calls %d · Reported %d/%d · Cache samples %d/%d"), r.Calls, r.UsageReportedCalls, r.Calls, r.CacheSampleCalls, r.Calls),
			tr("加权缓存命中 ", "Weighted cache hit rate ") + rate,
			tr("非缓存输入 ", "Uncached input ") + l.terminalCount(r.UncachedInputTokens) + tr(" · 缓存读 ", " · Cache reads ") + l.terminalCount(r.CacheReadTokens) + tr(" · 缓存写 ", " · Cache writes ") + l.terminalCount(r.CacheWriteTokens),
			tr("输出 ", "Output ") + l.terminalCount(r.OutputTokens) + tr(" · 其中推理 ", " · Includes reasoning ") + l.terminalCount(r.ReasoningTokens),
			fmt.Sprintf(tr("上报费用（百万分之一）%s · %d/%d", "Reported cost (millionths) %s · %d/%d"), l.terminalCosts(r.CostsMicros), cmp.Or(r.ReportedCostCalls, int64(len(r.CostsMicros))), r.Calls),
			fmt.Sprintf(tr("估算费用（百万分之一美元）%s · %d/%d", "Estimated cost (millionths of USD) %s · %d/%d"), l.terminalCount(r.EstimatedUSDMicros), r.EstimatedCostCalls, r.Calls),
		}
		s.rows = append(s.rows, inspectItem{label: label, body: strings.Join(lines, "\n")})
	}
	return s
}
