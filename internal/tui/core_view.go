package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type corePanelMode uint8

const (
	coreNoPanel corePanelMode = iota
	coreTasksPanel
	coreOutputPanel
	coreInteractionPanel
	coreSkillsPanel
)

func (m *coreModel) setPanel(mode corePanelMode) {
	m.closeConnect()
	m.motion.openPanel()
	if m.rewind != nil {
		m.rewind.cancel()
		m.rewind = nil
	}
	m.stopShared()
	m.stopSessions()
	m.stopCatalog()
	m.modelPicker = nil
	if m.handoff != nil {
		m.handoff.stopPrepare()
		m.handoff = nil
	}
	m.stopHandoffInfo()
	m.slash.selected = ""
	m.panel, m.panelMode, m.confirm = "", mode, coreRunView{}
}

func (m *coreModel) openPanel(content string) {
	m.setPanel(coreNoPanel)
	m.panel = content
	m.refresh(false)
}

func (m *coreModel) togglePanel(mode corePanelMode) {
	if m.panelMode == mode {
		m.closePanel()
		return
	}
	m.setPanel(mode)
	if mode == coreOutputPanel {
		m.outputKey("")
	}
	m.refresh(false)
}

func (m *coreModel) hasPanel() bool {
	if m.starProfiles.panel != nil {
		return true
	}
	return m.connectActive() || m.rewind != nil || m.panel != "" || m.sessions != nil || m.modelPicker != nil || m.handoff != nil || m.handoffInfo != nil || m.shared != nil || m.panelMode != coreNoPanel
}

func (m *coreModel) closePanel() bool {
	if !m.hasPanel() {
		return false
	}
	if m.panelMode == coreInteractionPanel {
		m.interactions.hidden = true
	}
	m.setPanel(coreNoPanel)
	m.refresh(false)
	return true
}

func (m *coreModel) panelText() string {
	if m.connectActive() {
		return m.connectText()
	}
	if m.modelPicker != nil {
		return m.modelPickerText()
	}
	if p := m.rewind; p != nil {
		rows, actions := p.lines(m.width)
		return m.pagedPanel(rows, p.scroll, actions)
	}
	if p := m.shared; p != nil {
		return m.pagedPanel(m.sharedRows(p), p.scroll, m.sharedActions(p))
	}
	if p := m.handoff; p != nil {
		return m.pagedPanel(m.handoffRows(p), p.scroll, m.handoffActions(p))
	}
	if p := m.handoffInfo; p != nil {
		return m.pagedPanel(m.handoffInfoRows(p), p.scroll, nil)
	}
	if m.panelMode == coreInteractionPanel {
		return m.interactionText()
	}
	if m.panelMode == coreSkillsPanel {
		return m.pagedPanel(m.skillsRows(), m.slash.scroll, nil)
	}
	var lines []string
	if m.sessions != nil {
		lines = append(lines, cleanCoreText(m.sessionsText()))
	} else if m.panelMode == coreOutputPanel && m.output.focus == (coreBlockID{}) {
		lines = append(lines, "暂无可展开的输出")
	} else if m.panel != "" {
		lines = append(lines, cleanCoreText(m.panel))
	}
	if m.confirm.gen != 0 && m.confirm == m.turnView() {
		lines = append(lines, "取消当前轮？再按 Esc 或 Enter 确认")
	}
	if text := m.slashCompletionText(m.outputAndPanelHeight() - len(lines) - 1); text != "" {
		lines = append(lines, text)
	}
	panel := ansi.Wrap(strings.Join(lines, "\n"), m.width, "")
	if m.panelMode != coreTasksPanel {
		return panel
	}
	budget := m.outputAndPanelHeight() - 1 // Keep one reply row visible.
	if panel == "" {
		return m.taskTreeText(budget)
	}
	return m.taskTreeText(budget-lipgloss.Height(panel)) + "\n" + panel
}

func (m *coreModel) outputAndPanelHeight() int {
	// Project/state, input separator and key hints each take one row.
	return m.height - m.input.Height() - 3 - lipgloss.Height(m.selectionText())
}

func (m *coreModel) panelPage(actions []string) int {
	return max(1, m.outputAndPanelHeight()-len(actions)-1)
}

func (m *coreModel) pagedPanel(rows []string, scroll int, actions []string) string {
	page := m.panelPage(actions)
	start := min(scroll, max(0, len(rows)-page))
	text := strings.Join(rows[start:min(len(rows), start+page)], "\n")
	if len(actions) != 0 {
		text += "\n" + strings.Join(actions, "\n")
	}
	return text
}

func (m *coreModel) scrollPanel(scroll *int, pressed string, rows, actions []string) {
	page := m.panelPage(actions)
	end := max(0, len(rows)-page)
	at := min(*scroll, end)
	switch pressed {
	case "up":
		at--
	case "down":
		at++
	case "pgup":
		at -= page
	case "pgdown":
		at += page
	case "home":
		at = 0
	case "end":
		at = end
	default:
		return
	}
	*scroll = min(end, max(0, at))
	m.refresh(false)
}

func (m *coreModel) selectionText() string {
	source := m.binding.selection
	current := "当前 · Core 默认"
	if source.Driver == "" && (m.target.TreeID != "" || m.target.Continue) {
		current = "当前 · 绑定未确认"
		if m.phase == coreCheckingReceipt {
			current = "当前 · Core 默认 · 等待绑定确认"
		}
	}
	if source.Driver != "" {
		current = strings.Join([]string{"当前", source.Driver, source.Model, source.Mode}, " · ")
		if source.Role != "" {
			current += " · 职责「" + source.Role + "」"
		}
	}
	if label := coreHandoffLabel(m.binding.handoffState); label != "" {
		current += " · " + label
	}
	lines := []string{current}
	if m.pendingHandoffs[m.draftKey] != nil {
		lines = append(lines, handoffCheckNotice)
	}
	if m.binding.handoffState != "" && m.client.Negotiated().Supports(localipc.GroupCore) {
		turn := localipc.RunParams{TreeID: m.root.TreeID, RunID: m.binding.runID}
		if text := m.handoffOutcomes[turn].summary; text != "" {
			lines = append(lines, text)
		}
	}
	next := m.selections[m.draftKey]
	if m.draftKey == "" && m.starStartPending() {
		lines = append(lines, "首轮待核实 · Ctrl+L → F3 查看原请求")
	}
	if next != (coreTurnSelection{}) {
		fields := []string{"下一轮"}
		if star := next.profile; star != nil {
			fields = append(fields, star.label(m))
		}
		if next.model != nil {
			driverID := next.model.targetDriver(m.currentDriver())
			if driverID == "" {
				driverID = "沿用当前 Driver"
			}
			fields = append(fields, driverID, next.model.ref)
		}
		if next.mode != nil {
			fields = append(fields, string(*next.mode))
		}
		if next.role != nil {
			fields = append(fields, "职责「"+*next.role+"」")
		}
		if next.needsHandoff(source) {
			fields = append(fields, "需交接确认")
		}
		lines = append(lines, strings.Join(fields, " · "))
	}
	for i, line := range lines {
		lines[i] = cleanCoreText(answerLine.Replace(line))
		if i == 0 || next != (coreTurnSelection{}) && i == len(lines)-1 {
			lines[i] = coreAbbreviate(lines[i], m.width)
		}
	}
	return ansi.Hardwrap(strings.Join(lines, "\n"), m.width, true)
}

func (m *coreModel) refresh(bottom bool) {
	bottom = bottom || m.atOutputBottom()
	m.refreshOutputFrame()
	if m.panelMode == coreOutputPanel {
		bottom = false
		if m.output.reveal {
			m.output.reveal = false
			if row, ok := m.outputPosition(m.output.focus, 0); ok {
				m.viewport.offset = row
			}
		}
	}
	m.placeOutput(bottom)
}

// Keep the identifying suffix of shared-prefix models and project names.
func coreAbbreviate(text string, width int) string {
	if width < 1 {
		return ""
	}
	cells := ansi.StringWidth(text)
	if cells <= width {
		return text
	}
	tail := ansi.Cut(text, cells-(width-1)/2, cells)
	return ansi.Truncate(text, max(0, width-1-ansi.StringWidth(tail)), "") + "…" + tail
}

// Only the most recent report from the visible root is known. Neither this
// counter nor an instantaneous context reading is the cost of the whole turn.
type coreUsage struct {
	window, last string
}

func (u *coreUsage) observe(e driver.Event) {
	if e.Type == driver.EventContextUsage {
		u.window = ""
		if c := e.ContextUsage; c != nil && !c.Cleared && !c.Estimated && c.WindowTokens > 0 && c.UsedTokens >= 0 {
			u.window = fmt.Sprintf("上下文 %d/%d tokens", c.UsedTokens, c.WindowTokens)
		}
	} else if e.Purpose == "" && e.Usage != nil {
		u.last = ""
		if e.Usage.Has(providerapi.UsageTotal) && e.Usage.TotalTokens >= 0 {
			u.last = fmt.Sprintf("最近报告 %d tokens", e.Usage.TotalTokens)
		}
	}
}

func (m *coreModel) header() string {
	state := taskStateName(m.root.State)
	style := muted
	switch m.phase {
	case coreOpening:
		state = "正在打开会话"
	case coreCheckingReceipt, coreRebuilding:
		state = "正在读取轮次"
	case coreReconnecting:
		state = "正在重新连接"
	case coreBlocked:
		style = danger
		if state == "" {
			state = "会话不可用"
		}
	default:
		switch m.root.State {
		case "completed":
			state, style = "✓ "+state, positive
		case "failed", "run_unresolved":
			state, style = "! "+state, danger
		case "cancelled":
			style = caution
		case "running":
			style = accent
		case "":
			state = "新会话"
		}
	}
	if m.waiting() {
		state = m.waitMark() + " " + state
	}
	project := cleanCoreText(answerLine.Replace(filepath.Base(m.cfg.Workspace)))
	title := coreAbbreviate(project, min(22, m.width/4))
	if m.width >= 72 {
		title = "StarsCode  " + title
	}
	parts := []string{accent.Bold(true).Render(title), style.Render(cleanCoreText(answerLine.Replace(state)))}
	if n := len(m.root.Pending); n != 0 {
		parts = append(parts, caution.Render(fmt.Sprintf("待处理 %d (F6)", n)))
	}
	if tier := m.binding.selection.PermissionTier; tier.Valid() {
		parts = append(parts, "权限 "+string(tier))
	}
	if id := m.root.RunID; id != "" {
		if m.root.TreeKind != localipc.TreeKindWorkflow {
			parts = append(parts, "F7 交接")
		}
		if m.client.Negotiated().Supports(localipc.GroupCore) {
			parts = append(parts, "F8 共享")
		}
	}
	for _, item := range []struct{ label, id string }{{"会话", m.root.TreeID}, {"轮次", m.root.RunID}} {
		if item.id != "" {
			parts = append(parts, muted.Render(item.label+" "+item.id[:min(8, len(item.id))]+"…"))
		}
	}
	return ansi.Truncate(strings.Join(parts, "  "), m.width, "…")
}

func (m *coreModel) inputLine() string {
	if !m.atOutputBottom() && !m.hasPanel() && m.notice != "" {
		return caution.Render(ansi.Truncate(cleanCoreText(answerLine.Replace(m.notice)), m.width, "…"))
	}
	if m.output.preview != "" && m.atOutputBottom() {
		text := strings.Join(strings.Fields(cleanCoreText(m.output.preview)), " ")
		const label = "临时预览 · "
		if start := ansi.StringWidth(label+text) - m.width; start > 0 {
			text = ansi.TruncateLeft(text, start+2, "…")
		}
		return caution.Render(ansi.Truncate(label+text, m.width, "…"))
	}
	label := "下一轮 · 沿用当前绑定"
	switch {
	case m.root.TreeKind == localipc.TreeKindWorkflow:
		label = starsReadOnly
	case m.busy():
		label = "本轮运行中，输入保留为下一轮草稿"
	case m.selections[m.draftKey] != (coreTurnSelection{}):
		label = "下一轮草稿"
	case m.binding.selection.Driver == "" && (m.target.TreeID != "" || m.target.Continue):
		label = "下一轮 · 绑定未确认"
	case m.binding.selection.Driver == "":
		label = "下一轮 · Core 默认"
	}
	usage := m.usage.window
	if usage == "" {
		usage = m.usage.last
	}
	if usage != "" && ansi.StringWidth(usage)+8 <= m.width {
		usage = "  " + usage
	} else {
		usage = ""
	}
	style, mark := muted, "─ "
	if m.motion.feedback > 0 {
		style, mark = danger, "! "
		if m.motion.success {
			style, mark = positive, "✓ "
		}
		style = style.Bold(m.motion.feedback > 1)
	} else if m.motion.focus > 0 && !m.hasPanel() {
		style = accent
	}
	left := ansi.Truncate(mark+label+" ", m.width-ansi.StringWidth(usage), "…")
	return style.Render(left+strings.Repeat("─", max(0, m.width-ansi.StringWidth(left+usage)))) + muted.Render(usage)
}

func (m *coreModel) renderPanel(panel string) string {
	lines := strings.Split(panel, "\n")
	for i, line := range lines {
		switch {
		case (m.sessions != nil || !m.hasPanel()) && strings.HasPrefix(line, "› "):
			lines[i] = m.connectRow(line, true)
		case m.handoff != nil && m.shared == nil && i == len(lines)-1 && m.handoffReady(m.handoff):
			lines[i] = m.connectRow(line, true)
		case i == 0:
			lines[i] = m.panelTitle(line)
		}
	}
	return strings.Join(lines, "\n")
}

func (m *coreModel) View() tea.View {
	if m.starProfiles.panel != nil {
		return m.starProfilesView()
	}
	if m.stars.open {
		return m.starsView()
	}
	current, staged, _ := strings.Cut(m.selectionText(), "\n")
	binding := accent
	switch m.binding.handoffState {
	case localipc.HandoffPending:
		binding = caution
	case localipc.HandoffUnconfirmed:
		binding = danger
	case localipc.HandoffApplied:
		binding = positive
	}
	before := m.header() + "\n" + binding.Bold(m.motion.feedback > 0).Render(current) + "\n" + m.viewportView() + "\n"
	if panel := m.panelText(); panel != "" {
		before += m.renderPanel(panel) + "\n"
	}
	before += m.inputLine() + "\n"
	after := ""
	if staged != "" {
		after = accent.Render(staged) + "\n"
	}
	hints := m.keyHints()
	if m.connectActive() && m.connectWaiting() {
		hints = m.waitMark() + " " + hints
	}
	content := before + m.input.View() + "\n" + after + muted.Render(ansi.Truncate(hints, m.width, "…"))
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.KeyboardEnhancements.ReportEventTypes = true
	if cursor := m.input.Cursor(); cursor != nil && !m.hasPanel() {
		cursor.Y += strings.Count(before, "\n")
		view.Cursor = cursor
	}
	return view
}

func (m *coreModel) keyHints() string {
	switch {
	case m.connectActive():
		return m.connectHints()
	case m.shared != nil:
		return m.sharedHints(m.shared)
	case m.handoff != nil:
		if m.handoff.stop != nil || m.handoff.stale {
			return "Esc 取消"
		}
		if m.handoff.editor != nil {
			return "Enter 重新准备 · Shift+Enter 换行 · Ctrl+U 清空 · Esc 取消"
		}
		if !m.handoffReady(m.handoff) {
			return "PgUp/PgDn 滚动 · Esc 取消"
		}
		return "←→ 选择 · Enter 执行 · e 编辑 · PgUp/PgDn 滚动 · Esc 取消"
	case m.handoffInfo != nil:
		if m.canRetryHandoff(m.handoffInfo) {
			return "n 重新预览 · PgUp/PgDn 滚动 · Esc/F7 收起"
		}
		return "PgUp/PgDn 滚动 · Esc/F7 收起"
	case m.panelMode == coreInteractionPanel:
		return m.interactionHints()
	case m.panelMode == coreSkillsPanel:
		return "↑↓ / PgUp/PgDn 滚动 · Esc 收起"
	case m.sessions != nil:
		return "↑↓ 选择 · Enter 打开 · Esc 收起 · F5 任务树"
	case m.modelPicker != nil:
		if m.modelPicker.editor != nil {
			return "←→ 编辑 · Enter 暂存 · Esc 收起"
		}
		if m.width < 62 {
			return "↑↓ 选  Enter 暂存  + 添加  F2 管理  Esc 退"
		}
		return "↑↓ 选择  PgUp/PgDn 翻页  Enter 暂存  + 添加  F2 管理  Esc 清空/返回"
	case m.panelMode == coreTasksPanel:
		if m.taskCandidateText() != "" {
			return "↑↓ 选择 · ←→ 折叠/展开 · PgUp/PgDn 候选详情 · Esc/F5 收起"
		}
		return "↑↓ 选择 · ←→ 折叠/展开 · Esc/F5 收起"
	case m.panelMode == coreOutputPanel && m.output.focus == (coreBlockID{}):
		return "Esc/Ctrl+O 返回 · Ctrl+C 退出"
	case m.panelMode == coreOutputPanel:
		return "↑↓ 选择 · Enter 展开/折叠 · Esc 返回 · PgUp/PgDn 滚动"
	case m.panel != "":
		return "Esc 收起面板"
	}
	if matches, notice := m.slashMatches(); len(matches) != 0 || notice != "" {
		if len(matches) != 0 {
			return "↑↓ 选择 · 选中后 Enter 补全 · Esc 收起 · Tab 模式"
		}
		return "Esc 收起候选 · Tab 模式"
	}
	send := "PgUp/PgDn 滚动"
	if m.canCancel() {
		send = "Esc 取消"
	} else if m.root.TreeKind != localipc.TreeKindWorkflow && m.readyToWrite() && !m.busy() && m.initialModelError == "" {
		send = "Enter 发送"
	}
	if badge := m.starsBadge(); badge != "" {
		send = badge + "  " + send
	}
	hints := send + "  Ctrl+L 模型  Tab 模式  Ctrl+S 会话  Ctrl+O 输出  F5 任务  F6 待办"
	if m.width < 72 {
		return send + "  Ctrl+L 模型  Tab 模式  F6 待办  Ctrl+S 会话"
	}
	if m.width >= 100 {
		hints += "  Shift+Enter 换行  Ctrl+C 退出"
	}
	return hints
}
