package tui

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (m *coreModel) starsPage() int { return max(1, m.height-5) }

func (m *coreModel) starsView() tea.View {
	s := &m.stars
	if p := s.chains.panel; p != nil {
		return p.view(m)
	}
	title, summary, info, note, hints := "群星 · 1 任务   2 星链   3 角色", "", "", cmp.Or(s.problem, s.note), ""
	if m.client.Disconnected() {
		note = starsOffline
		if m.phase == coreReconnecting {
			note = "正在重新连接 Core"
		}
	}
	if n := len(s.pending); n > 0 && s.watch == nil {
		title += fmt.Sprintf("   U 待核实 %d", n)
	}
	if n := len(s.controls.pending); n > 0 {
		title += fmt.Sprintf("   V 控制回执 %d", n)
	}
	if n := s.chains.pendingCount(); n > 0 {
		title += fmt.Sprintf("   2 星链待核实 %d", n)
	}
	var body []string
	switch {
	case s.controls.panel != nil:
		title = "群星 · 执行控制"
		summary, body, info, note, hints = s.controls.panel.view(m)
	case s.help:
		summary, hints = "键盘操作", "↑↓ 滚动  Esc 返回"
		body = m.starsScrolled(m.starsHelp(), s.scroll)
	case s.confirm != nil || s.receipt != nil:
		summary, hints = m.starsWriteHints()
		body = m.starsScrolled(m.starsWriteLines(), s.scroll)
	case s.watch != nil:
		summary, body, info, hints = m.starsGraphView()
	default:
		summary, body, info, hints = m.starsListView()
	}
	if s.waiting() {
		title = m.waitMark() + " " + title
	}
	if note == "" && len(s.pending) > 0 && s.receipt == nil && s.watch == nil {
		note = "U 查看并核实原请求"
	}
	if note == "" {
		note = "? 帮助   F4 返回 Agent"
	}
	if m.height < 6 {
		body = body[:min(1, len(body))]
	}
	lines := []string{m.panelTitle(ansi.Truncate(title, m.width, "…")), ansi.Truncate(connectTextLine(summary), m.width, "…")}
	for len(body) < m.starsPage() {
		body = append(body, "")
	}
	lines = append(lines, body...)
	if m.height >= 6 {
		lines = append(lines, muted.Render(coreAbbreviate(connectTextLine(info), m.width)))
	}
	lines = append(lines, caution.Render(ansi.Truncate(connectTextLine(note), m.width, "…")), accent.Render(ansi.Truncate(hints, m.width, "…")))
	content := strings.Join(lines[:min(len(lines), m.height)], "\n")
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.KeyboardEnhancements.ReportEventTypes = true
	return view
}

func (m *coreModel) starsWrap(lines ...string) []string {
	for i := range lines {
		lines[i] = connectTextLine(lines[i])
	}
	return strings.Split(ansi.Hardwrap(strings.Join(lines, "\n"), m.width, true), "\n")
}

func (m *coreModel) starsScrolled(lines []string, scroll int) []string {
	first := min(scroll, max(0, len(lines)-m.starsPage()))
	return lines[first:min(len(lines), first+m.starsPage())]
}

func (m *coreModel) starsHelp() []string {
	return m.starsWrap(
		"1 任务   2 星链   3 角色   F4 返回 Agent   Esc 逐层返回",
		"C 准备同类任务（须核对原版本）",
		"Tab / ← → 切换当前、历史和归档",
		"↑↓ 选择   PgUp/PgDn 翻页   Home/End 首尾",
		"/ 搜索已加载的标题、项目、分支、星链、状态或 ID",
		"Enter 应用搜索   Ctrl+U 清空   Esc 取消或清除",
		"W 当前项目 / 全部项目   F 仅待办   N 下个待办",
		"M 加载更多历史或归档   R 刷新或重连",
		"Enter 查看执行图   Tab 切节点   N 定位待办节点",
		"→ 查看依赖、输入、产物版本和尝试   ↑↓ 滚动   ← 返回",
		"人工门沿用恒星轮次，历史中的产物只显示执行图能核对的版本",
		"图内 H 执行历史   D 文件差异   U 逐轮用量   B 任务记录",
		"H 默认本次执行，Tab 看历次或定位所选执行，U 查对应轮次",
		"B 用 Tab / Shift+Tab 切分区，进度含行星交付和验收依据",
		"D 默认整个工作目录，含任务前改动，无法判断本任务归属",
		"D / U 用 Tab 选轮次，轮次差异需要空闲任务和检查点",
		"只读详情 ↑↓ 选择或滚动   Enter 查看   [ 上页   ] 下页",
		"历史 [ 更早   ] 更晚   R 从首页重读   Esc 逐层返回",
		"图内 Enter 处理待决策或失租，无待项时看节点详情",
		"A 补充要求   F6 当前树审批与提问   M 更多操作 / 控制回执",
		"F6 内 Tab 切待项，Ctrl+P/N 切题或门输入，E 拒绝意见，P 材料",
		"人工门 M 核对媒体，S 导出已核实的行星生成图，Esc 返回审批",
		"调整额度填新上限，← → 切换下次尝试节点，Home 回到核对",
		"失租和写入未确认先用空格核实影响，失租时 T 切换同时终止实例",
		"M 可继续、重定向、调整参数、裁决、取消或终止，按当前允许动作显示",
		"PgUp/PgDn 滚动核对   → 准备确认   Enter 提交   Esc 返回",
		"输入时 Ctrl+U 清空   Shift+Enter 换行   Enter 核对",
		"P 置顶或取消   A 归档或恢复   D 永久删除已归档任务",
		"列表 U 看会话回执，V 看控制回执   Tab 切换原请求   R 只查原回执",
		"V 逐笔人工核实后解除锁定，不会重发",
	)
}

func (m *coreModel) starsListView() (string, []string, string, string) {
	s := &m.stars
	name := [...]string{"当前", "历史", "归档"}[s.view]
	scope := "全部项目"
	if s.project {
		scope = "当前项目"
	}
	if s.todo {
		scope += " · 仅待办"
	}
	summary := fmt.Sprintf("%s %d  %s", name, len(s.shown), scope)
	if s.view == 0 {
		summary = fmt.Sprintf("%s %d · 待办 %d  %s", name, len(s.shown), starsTodoCount(s.shown), scope)
	}
	if s.partial {
		summary = "部分 · " + summary
	}
	if s.after != "" {
		summary = "M 更多 · " + summary
	}
	hints := "Tab 切换   / 搜索   N 待办   Enter 执行图   P 置顶   A 归档/恢复   D 删除"
	if m.width < 55 {
		hints = "Tab 切换  / 搜索  N 待办  ? 帮助"
	}
	if s.filter != "" {
		summary += " · /" + starText(s.filter)
	}
	if s.search != nil {
		// Check the complete input before scrolling or inserting the cursor.
		summary = starText(s.search.text)
		if summary == s.search.text {
			summary = coreAnswerEditorText(*s.search, m.width)
		}
		hints = "Enter 应用   Esc 取消   Ctrl+U 清空"
	}
	if len(s.shown) == 0 {
		empty := "暂无匹配的任务"
		switch {
		case s.list != nil:
			empty = "正在读取跨项目任务"
		case s.problem != "":
			empty = "任务列表不可用"
		case s.after != "":
			empty = "按 M 继续读取"
		}
		return summary, []string{ansi.Truncate(empty, m.width, "…")}, "", hints
	}
	var lines []string
	page := m.starsPage()
	first := max(0, min(s.focus-page/2, len(s.shown)-page))
	for i := first; i < min(first+page, len(s.shown)); i++ {
		row := s.shown[i]
		mark := "  "
		if s.focus == i {
			mark = "› "
		}
		if row.PinnedAt != "" {
			mark += "★ "
		}
		if s.locked(row.TreeID) {
			mark += "锁 "
		}
		text := fmt.Sprintf("%s%s  %s · %s · %s", mark, starsStatus(row.Status), starText(row.Title), filepath.Base(starText(row.Workspace)), starText(row.WorkflowName))
		lines = append(lines, m.connectRow(ansi.Truncate(text, m.width, "…"), s.focus == i))
	}
	r := s.current()
	info := fmt.Sprintf("%d/%d  %s · %s · %s", s.focus+1, len(s.shown), starsProject(r), starText(r.WorkflowName), r.TreeID)
	return summary, lines, info, hints
}

func starsProject(r localipc.WorkflowSessionSummary) string {
	project := starText(r.Workspace)
	if r.Branch != "" {
		project += " [" + starText(r.Branch) + "]"
	}
	return project
}

func (m *coreModel) starsGraphView() (string, []string, string, string) {
	w := m.stars.watch
	v := w.snapshot
	title := starText(cmp.Or(w.row.Title, w.row.TreeID))
	if !m.starsGraphCurrent() {
		text := "执行图不可用"
		if w.loading {
			text = "正在读取完整执行图"
		}
		return w.row.TreeID, []string{ansi.Truncate(text, m.width, "…")}, "", "Esc 任务   R 重读"
	}
	if w.inspect != nil {
		return m.starInspectView(w.inspect)
	}
	st, g := v.Items["state"].State, v.Items["graph"].Graph
	summary := fmt.Sprintf("%s · 尝试 %d · 剩余 %d · %s", starsGraphStatus(v), st.TotalAttempts, st.RemainingAttempts, title)
	if st.PendingRequirements > 0 {
		summary = fmt.Sprintf("补充待处理 %d · ", st.PendingRequirements) + summary
	}
	if w.row.ArchivedAt != "" {
		summary = "归档只读 · " + summary
	} else if m.stars.locked(w.row.TreeID) || m.stars.controls.find(w.row.TreeID) != nil {
		summary = "写入待核实 · 只读 · " + summary
	}
	info := fmt.Sprintf("%d/%d · %s · 图版本 %d", w.focus+1, len(g.Nodes), starText(starsProject(w.row)), v.StateSeq)
	shortcuts := "M 操作  F6 审批  A 补充  H 历史  D 差异  U 用量  B 记录"
	if m.width < 60 {
		shortcuts = "M F6 A H D U B · ? 帮助"
	}
	if w.detail {
		return summary, m.starsScrolled(m.starsNodeLines(), w.scroll), info, shortcuts + "  ↑↓ 滚动  Tab 切节点  Esc 返回"
	}
	var lines []string
	page := m.starsPage()
	width := m.width
	if m.width >= 106 {
		width = m.width / 2
	}
	active := starRunningNode(v)
	first := max(0, min(w.focus-page/2, len(g.Nodes)-page))
	for i := first; i < min(first+page, len(g.Nodes)); i++ {
		n := g.Nodes[i]
		node := v.Items["node/"+n.NodeID].Node
		mark := "  "
		if i == w.focus {
			mark = "› "
		}
		var parents, children, rework []string
		routeChanged := false
		for _, e := range g.Edges {
			if e.From == n.NodeID {
				routeChanged = routeChanged || w.changedEdges[e.EdgeID]
				if e.Kind == workflow.Rework {
					rework = append(rework, e.To)
				}
			}
			if e.To == n.NodeID && e.Kind != workflow.Rework && !slices.Contains(parents, e.From) {
				parents = append(parents, e.From)
			}
			if e.From == n.NodeID && e.Kind != workflow.Rework && !slices.Contains(children, e.To) {
				children = append(children, e.To)
			}
		}
		state := starExecutionState(v, n)
		text := fmt.Sprintf("%s · %s %s", state, starsKind(n.Kind), n.NodeID)
		if len(parents) > 0 {
			text += " ← " + strings.Join(parents, ", ")
		}
		if len(children) > 1 {
			text += " · 分支 → " + strings.Join(children, ", ")
		}
		if node.OutputAttemptNo > 0 {
			text += fmt.Sprintf(" · 产物 #%d", node.OutputAttemptNo)
		}
		if len(rework) != 0 {
			text += " · 返工 → " + strings.Join(rework, ", ")
		}
		if active == n.NodeID && m.motion.enabled {
			mark = strings.TrimSuffix(mark, " ") + m.waitMark()
		}
		line := ansi.Truncate(mark+starText(text), width, "…")
		line = m.starNodeStyle(node, line, i == w.focus, routeChanged)
		lines = append(lines, m.connectRow(line, i == w.focus))
	}
	if width != m.width {
		details := m.inspectNodeLines(m.width - width - 3)
		for i, line := range details[:min(len(details), page)] {
			if i == len(lines) {
				lines = append(lines, "")
			}
			lines[i] += strings.Repeat(" ", width-ansi.StringWidth(lines[i])) + " │ " + line
		}
	}
	return summary, lines, info, shortcuts + "  Enter 决策/详情  → 详情  N 待办  R 重读  Esc 返回"
}

func starsKind(k workflow.Kind) string {
	switch k {
	case workflow.Star:
		return "恒星"
	case workflow.Planet:
		return "行星"
	case workflow.HumanGate:
		return "人工门"
	}
	return string(k)
}

func starsNodeState(node *localipc.WorkflowNode) string {
	switch {
	case node.CancelRequested:
		return "已请求取消"
	case node.Status == workflow.NodeWaiting && node.InteractionID != "":
		return "待审批"
	case node.Ready && (node.Status == workflow.NodeFailed || node.Status == workflow.NodeInvalidated):
		return starsStatus(node.Status) + " · 已就绪"
	case node.Ready:
		return "已就绪"
	case node.Status == workflow.NodeWaiting && node.InteractionID == "":
		return "等待中"
	default:
		return starsStatus(node.Status)
	}
}

func (m *coreModel) starsNodeLines() []string {
	return m.inspectNodeLines(m.width)
}

func (m *coreModel) inspectNodeLines(width int) []string {
	w := m.stars.watch
	v := w.snapshot
	g := v.Items["graph"].Graph
	n := g.Nodes[w.focus]
	node := v.Items["node/"+n.NodeID].Node
	lines := []string{
		starsKind(n.Kind) + " " + n.NodeID + " · " + starExecutionState(v, n),
	}
	if n.Kind != workflow.HumanGate {
		lines = append(lines, fmt.Sprintf("尝试 %d · 重试 %d · 可重试 %d", node.AttemptNo, node.Retries, node.RemainingRetries))
	}
	if node.Valid && (n.Kind != workflow.Star || len(node.Outputs) > 0) {
		lines = append(lines, "当前结果有效")
	}
	if node.Unmet {
		lines = append(lines, "尚未满足要求")
	}
	if slices.Contains(g.TerminalIDs, n.NodeID) {
		lines = append(lines, "终点节点")
	}
	if p := v.Items["pending"].Pending; p != nil {
		lines = append(lines, strings.TrimSpace(starsStatus(p.Kind)+" "+p.NodeID+" "+p.Reason))
	}
	if node.Status == workflow.NodeWaiting && node.InteractionID != "" {
		lines = append(lines, "待审批 #"+node.InteractionID)
	}
	if node.Review != "" {
		review := "审阅 · " + starsStatus(node.Review)
		if node.ReviewSeq != 0 {
			review += fmt.Sprintf(" #%d", node.ReviewSeq)
		}
		lines = append(lines, review)
	}
	lines = append(lines, starAcceptanceLines(v.Items["state"].State)...)
	lines = append(lines, "依赖与去向")
	var rows []string
	add := func(text string, changed bool) {
		for _, line := range coreWrappedLines(starText(text), width) {
			if changed && m.motion.starFrames > 0 {
				line = accent.Bold(true).Render(line)
			}
			rows = append(rows, line)
		}
	}
	for i, text := range lines {
		add(text, i == 0 && w.changed[n.NodeID])
	}
	for _, e := range g.Edges {
		if e.From != n.NodeID && e.To != n.NodeID {
			continue
		}
		edge := v.Items["edge/"+e.EdgeID].Edge
		kind := map[string]string{workflow.Delegate: "分派", workflow.Precedes: "先后", workflow.Artifact: "产物", workflow.Rework: "返工"}[e.Kind]
		from, to := e.From, e.To
		if e.Kind == workflow.Artifact {
			from += "." + e.OutputPort
			to += "." + e.InputPort
		}
		line := kind + " · " + from + " → " + to
		if edge.Traversed {
			line += " · 已走"
		}
		if e.Kind == workflow.Rework {
			line += fmt.Sprintf(" · 返工 %d · 剩余 %d", edge.Reworks, edge.RemainingReworks)
			if edge.ReviewSeq != 0 {
				line += fmt.Sprintf(" · 可用审阅 #%d", edge.ReviewSeq)
			}
		} else {
			line += starPrerequisite(v, e)
		}
		add(line, w.changedEdges[e.EdgeID])
	}
	lines = starVersionLines(v, node)
	if node.AdmissionSeq != 0 {
		lines = append(lines, fmt.Sprintf("执行 #%d · H 查看历史", node.AdmissionSeq))
	}
	if node.RunID != "" {
		lines = append(lines, "轮次 "+node.RunID)
	}
	if node.TaskID != "" {
		lines = append(lines, "任务 "+node.TaskID)
	}
	lines = append(lines, starDeclaration(g, n)...)
	if w.detail && !m.client.Negotiated().Allows(localipc.TurnUsage) {
		lines = append(lines, strings.Split(inspectBudget(v), "\n")...)
	}
	lines = append(lines, cmp.Or(w.row.Title, w.row.WorkflowName), starsProject(w.row), "树 "+w.row.TreeID,
		fmt.Sprintf("树头 %d · 图版本 %d", v.HeadSeq, v.StateSeq))
	for _, text := range lines {
		add(text, false)
	}
	return rows
}

func (m *coreModel) starsWriteHints() (string, string) {
	s := &m.stars
	if w := s.confirm; w != nil {
		label := "确认" + w.label
		if s.receipt == w {
			label = "已人工核实该笔，解除锁定？"
		}
		if s.armed {
			return label, "Enter 确认   ← 取消确认   Esc 返回"
		}
		return label, "→ 准备确认   Esc 返回   ↑↓ 滚动"
	}
	return fmt.Sprintf("原写入 %d/%d · %s", slices.Index(s.pending, s.receipt)+1, len(s.pending), s.receipt.label),
		"R 查回执   V 人工核实   Tab 切换   Esc 返回"
}

func (m *coreModel) starsWriteLines() []string {
	s := &m.stars
	w := cmp.Or(s.confirm, s.receipt)
	r := w.row
	var lines []string
	if m.client.Negotiated().Allows(localipc.ListWorkflowSessions) {
		lines = append(lines, w.label+" · "+starText(r.Title), starsProject(r))
	}
	lines = append(lines, "树 "+r.TreeID, fmt.Sprintf("树头 %d", r.HeadSeq))
	if w.query.Method == localipc.DeleteRoot {
		lines = append([]string{"永久删除此任务及记录，无法撤销"}, lines...)
	}
	if s.receipt != nil {
		lines = append(lines, "原实例 "+w.query.OriginInstance, "方法 "+w.query.Method)
		if w.query.RequestID != "" {
			lines = append(lines, "请求 "+w.query.RequestID)
		}
		switch {
		case w.job != nil:
			lines = append(lines, "等待原请求，不能重复提交")
		case s.confirm == w:
			lines = append(lines, "仅在你已逐笔核实实际结果后确认。不会重发。")
		default:
			lines = append(lines, "结果待核实，锁定此任务的写入。R 只查原回执，V 确认已人工核实。")
		}
	}
	return m.starsWrap(lines...)
}
