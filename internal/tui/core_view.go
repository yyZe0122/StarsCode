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
	m.closePalette()
	m.closeTerminal()
	m.closeChatMedia()
	if m.agentControlActive() {
		m.closeAgentControl()
	}
	m.closeReview()
	m.closeConnect()
	m.motion.openPanel()
	if m.rewind != nil {
		m.rewind.cancel()
		m.rewind = nil
	}
	m.stopShared()
	m.stopSessions()
	m.stopSessionDirectory()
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
	if m.palette.panel != nil || m.terminalActive() || m.starProfiles.panel != nil || m.directory != nil ||
		m.chatMedia.panel != nil || m.agentControlActive() || m.review != nil {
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
	tr := m.ui().text
	if m.connectActive() {
		return m.connectText()
	}
	if m.modelPicker != nil {
		return m.modelPickerText()
	}
	if p := m.rewind; p != nil {
		rows, actions := p.lines(m.width, m.ui())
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
		lines = append(lines, tr("暂无可展开的输出", "No output to expand"))
	} else if m.panel != "" {
		lines = append(lines, cleanCoreText(m.panel))
	}
	if m.confirm.gen != 0 && m.confirm == m.turnView() {
		lines = append(lines, m.agentCancelNotice())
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

func (m *coreModel) panelLayout() (height int, standalone bool) {
	// Project/state, input separator and key hints each take one row.
	height = m.height - m.input.Height() - 3 - lipgloss.Height(m.selectionText())
	// A review needs room for its target, content and action. On a short
	// terminal give it the inactive chat rows, retaining the key hints.
	if height < 4 && (m.modelPicker != nil || m.connect.panel != nil || m.handoff != nil || m.handoffInfo != nil || m.shared != nil) {
		return m.height, true
	}
	return height, false
}

func (m *coreModel) outputAndPanelHeight() int {
	height, _ := m.panelLayout()
	return height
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
	tr := m.ui().text
	source := m.binding.selection
	current := tr("当前 · Core 默认", "Current · Core default")
	if source.Driver == "" && (m.target.TreeID != "" || m.target.Continue) {
		current = tr("当前 · 绑定未确认", "Current · Binding unconfirmed")
		if m.phase == coreCheckingReceipt {
			current = tr("当前 · Core 默认 · 等待绑定确认", "Current · Core default · Awaiting binding")
		}
	}
	if source.Driver != "" {
		current = strings.Join([]string{tr("当前", "Current"), source.Driver, source.Model, source.Mode}, " · ")
		if source.Role != "" {
			current += tr(" · 职责「", " · Role “") + source.Role + tr("」", "”")
		}
	}
	if label := m.ui().coreHandoffLabel(m.binding.handoffState); label != "" {
		current += " · " + label
	}
	lines := []string{current}
	if m.pendingHandoffs[m.draftKey] != nil {
		lines = append(lines, m.ui().handoffCheckNotice())
	}
	if m.binding.handoffState != "" && m.client.Negotiated().Supports(localipc.GroupCore) {
		turn := localipc.RunParams{TreeID: m.root.TreeID, RunID: m.binding.runID}
		if text := m.handoffOutcomes[turn].summary; text != "" {
			lines = append(lines, text)
		}
	}
	next := m.selections[m.draftKey]
	if m.draftKey == "" && m.starStartPending() {
		lines = append(lines, tr("首轮待核实 · Ctrl+L → F3 查看原请求", "First turn unverified · Ctrl+L → F3 for original request"))
	}
	if next != (coreTurnSelection{}) {
		fields := []string{tr("下一轮", "Next turn")}
		if star := next.profile; star != nil {
			fields = append(fields, star.label(m))
		}
		if next.model != nil {
			driverID := next.model.targetDriver(m.currentDriver())
			if driverID == "" {
				driverID = tr("沿用当前 Driver", "Current driver")
			}
			fields = append(fields, driverID, next.model.ref)
		}
		if next.mode != nil {
			fields = append(fields, string(*next.mode))
		}
		if next.role != nil {
			fields = append(fields, tr("职责「", "Role “")+*next.role+tr("」", "”"))
		}
		fields = append(fields, next.modelOptions(m.ui())...)
		if next.needsHandoff(source) {
			fields = append(fields, tr("需交接确认", "Confirm handoff"))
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
			u.window = fmt.Sprintf("%d/%d tokens", c.UsedTokens, c.WindowTokens)
		}
	} else if e.Purpose == "" && e.Usage != nil {
		u.last = ""
		if e.Usage.Has(providerapi.UsageTotal) && e.Usage.TotalTokens >= 0 {
			u.last = fmt.Sprintf("%d tokens", e.Usage.TotalTokens)
		}
	}
}

func (m *coreModel) header() string {
	tr := m.ui().text
	state := m.ui().taskStateName(m.root.State)
	style := muted
	switch m.phase {
	case coreOpening:
		state = tr("正在打开会话", "Opening session")
	case coreCheckingReceipt, coreRebuilding:
		state = tr("正在读取轮次", "Loading turn")
	case coreReconnecting:
		state = tr("正在重新连接", "Reconnecting")
	case coreBlocked:
		style = danger
		if state == "" {
			state = tr("会话不可用", "Session unavailable")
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
			state = tr("新会话", "New session")
		}
	}
	if m.waiting() {
		state = m.waitMark() + " " + state
	}
	project := starText(filepath.Base(m.cfg.Workspace))
	title := coreAbbreviate(project, min(22, m.width/4))
	if m.width >= 72 {
		title = "StarsCode  " + title
	}
	parts := []string{accent.Bold(true).Render(title), style.Render(cleanCoreText(answerLine.Replace(state)))}
	if m.preferenceWarning() != "" {
		parts = append(parts, caution.Render(tr("仅内存 · F1 偏好", "Memory only · F1 preferences")))
	}
	if n := len(m.root.Pending); n != 0 {
		parts = append(parts, caution.Render(fmt.Sprintf(tr("待处理 %d (F6)", "Pending %d (F6)"), n)))
	}
	if tier := m.binding.selection.PermissionTier; tier.Valid() {
		parts = append(parts, tr("权限 ", "Permissions ")+string(tier))
	}
	if id := m.root.RunID; id != "" {
		if m.root.TreeKind != localipc.TreeKindWorkflow {
			parts = append(parts, tr("F7 交接", "F7 Handoff"))
		}
		if m.client.Negotiated().Supports(localipc.GroupCore) {
			parts = append(parts, tr("F8 共享", "F8 Shared"))
		}
	}
	for _, item := range []struct{ label, id string }{{tr("会话", "Session"), m.root.TreeID}, {tr("轮次", "Turn"), m.root.RunID}} {
		if item.id != "" {
			parts = append(parts, muted.Render(item.label+" "+item.id[:min(8, len(item.id))]+"…"))
		}
	}
	return ansi.Truncate(strings.Join(parts, "  "), m.width, "…")
}

func (m *coreModel) inputLine() string {
	tr := m.ui().text
	if !m.atOutputBottom() && !m.hasPanel() && m.notice != "" {
		return caution.Render(ansi.Truncate(cleanCoreText(answerLine.Replace(m.notice)), m.width, "…"))
	}
	if m.output.preview != "" && m.atOutputBottom() {
		text := strings.Join(strings.Fields(cleanCoreText(m.output.preview)), " ")
		label := tr("临时预览 · ", "Preview · ")
		if start := ansi.StringWidth(label+text) - m.width; start > 0 {
			text = ansi.TruncateLeft(text, start+2, "…")
		}
		return caution.Render(ansi.Truncate(label+text, m.width, "…"))
	}
	label := tr("下一轮 · 沿用当前绑定", "Next turn · Keep current binding")
	switch {
	case m.root.TreeKind == localipc.TreeKindWorkflow:
		label = m.ui().starsReadOnly()
	case m.sessionReadOnly():
		label = m.sessionReadOnlyReason()
	case m.busy():
		label = tr("本轮运行中，输入保留为下一轮草稿", "Running · Input stays in the next draft")
	case m.selections[m.draftKey] != (coreTurnSelection{}):
		label = tr("下一轮草稿", "Next draft")
	case m.binding.selection.Driver == "" && (m.target.TreeID != "" || m.target.Continue):
		label = tr("下一轮 · 绑定未确认", "Next turn · Binding unconfirmed")
	case m.binding.selection.Driver == "":
		label = tr("下一轮 · Core 默认", "Next turn · Core default")
	}
	label = m.agentInputLabel(label)
	usage := m.usage.window
	if usage != "" {
		usage = tr("上下文 ", "Context ") + usage
	} else if m.usage.last != "" {
		usage = tr("最近报告 ", "Last report ") + m.usage.last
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
	if m.palette.panel != nil {
		return m.paletteView()
	}
	if m.terminalActive() {
		return m.terminalView()
	}
	if m.starProfiles.panel != nil {
		return m.starProfilesView()
	}
	if m.stars.open {
		return m.starsView()
	}
	if m.directory != nil {
		return m.sessionDirectoryView()
	}
	if m.chatMedia.panel != nil {
		return m.chatMediaView()
	}
	if m.agentControlActive() {
		return m.agentControlView()
	}
	if m.review != nil {
		return m.reviewView()
	}
	if _, standalone := m.panelLayout(); standalone {
		lines := strings.Split(m.renderPanel(m.panelText()), "\n")
		lines = lines[:min(len(lines), max(1, m.height-1))]
		if m.height > 1 {
			lines = append(lines, muted.Render(m.keyHints()))
		}
		for i, line := range lines {
			lines[i] = ansi.Truncate(line, m.width, "…")
		}
		return m.chatView(strings.Join(lines, "\n"))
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
	input := m.input
	if m.englishUI() {
		input.Placeholder = "Type a message"
	}
	content := before + input.View() + "\n" + after + muted.Render(ansi.Truncate(hints, m.width, "…"))
	view := m.chatView(content)
	if cursor := m.input.Cursor(); cursor != nil && !m.hasPanel() {
		cursor.Y += strings.Count(before, "\n")
		view.Cursor = cursor
	}
	return view
}

func (m *coreModel) chatView(content string) tea.View {
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.KeyboardEnhancements.ReportEventTypes = true
	return view
}

func (m *coreModel) keyHints() string {
	tr := m.ui().text
	switch {
	case m.connectActive():
		return m.connectHints()
	case m.shared != nil:
		return m.sharedHints(m.shared)
	case m.handoff != nil:
		if m.handoff.stop != nil || m.handoff.stale {
			return tr("Esc 取消", "Esc cancel")
		}
		if m.handoff.editor != nil {
			return tr("Enter 重新准备 · Shift+Enter 换行 · Ctrl+U 清空 · Esc 取消", "Enter preview again · Shift+Enter newline · Ctrl+U clear · Esc cancel")
		}
		if !m.handoffReady(m.handoff) {
			return tr("PgUp/PgDn 滚动 · Esc 取消", "PgUp/PgDn scroll · Esc cancel")
		}
		return tr("←→ 选择 · Enter 执行 · e 编辑 · PgUp/PgDn 滚动 · Esc 取消", "←→ choose · Enter apply · E edit · PgUp/PgDn scroll · Esc cancel")
	case m.handoffInfo != nil:
		if m.canRetryHandoff(m.handoffInfo) {
			return tr("n 重新预览 · PgUp/PgDn 滚动 · Esc/F7 收起", "N new preview · PgUp/PgDn scroll · Esc/F7 close")
		}
		return tr("PgUp/PgDn 滚动 · Esc/F7 收起", "PgUp/PgDn scroll · Esc/F7 close")
	case m.panelMode == coreInteractionPanel:
		return m.interactionHints()
	case m.panelMode == coreSkillsPanel:
		return tr("↑↓ / PgUp/PgDn 滚动 · Esc 收起", "↑↓ / PgUp/PgDn scroll · Esc close")
	case m.sessions != nil:
		return tr("Tab 会话目录 · ↑↓ 选择 · Enter 打开 · Esc 收起 · F5 任务树", "Tab directory · ↑↓ select · Enter open · Esc close · F5 tasks")
	case m.modelPicker != nil:
		if p := m.modelPicker.options; p != nil {
			return p.hints()
		}
		if m.modelPicker.editor != nil {
			return tr("←→ 编辑 · Enter 暂存 · Esc 收起", "←→ edit · Enter stage · Esc close")
		}
		if m.width < 62 {
			return tr("F10 选项  Enter 暂存  + 添加  F2 管理  Esc 退", "F10 options  Enter stage  + add  F2 manage  Esc")
		}
		return tr("F10 选项  ↑↓ 选择  PgUp/PgDn 翻页  Enter 暂存  + 添加  F2 管理  Esc 返回", "F10 options  ↑↓ select  PgUp/PgDn page  Enter stage  + add  F2 manage  Esc back")
	case m.panelMode == coreTasksPanel:
		if m.root.TreeKind != localipc.TreeKindWorkflow {
			return tr("↑↓ 选 · H 执行 · B 记录 · D 差异 · R 规则 · C 取消本次执行 · ←→ 折叠/展开 · Esc 返回", "↑↓ select · H runs · B notes · D diff · R rules · C cancel execution · ←→ fold · Esc back")
		}
		if m.taskCandidateText() != "" {
			return tr("↑↓ 选择 · ←→ 折叠/展开 · PgUp/PgDn 候选详情 · Esc/F5 收起", "↑↓ select · ←→ fold · PgUp/PgDn candidates · Esc/F5 close")
		}
		return tr("↑↓ 选择 · ←→ 折叠/展开 · Esc/F5 收起", "↑↓ select · ←→ fold · Esc/F5 close")
	case m.panelMode == coreOutputPanel && m.output.focus == (coreBlockID{}):
		return tr("Esc/Ctrl+O 返回 · Ctrl+C 退出", "Esc/Ctrl+O back · Ctrl+C quit")
	case m.panelMode == coreOutputPanel:
		return tr("↑↓ 选择 · Enter 展开/折叠 · Esc 返回 · PgUp/PgDn 滚动", "↑↓ select · Enter toggle · Esc back · PgUp/PgDn scroll")
	case m.panel != "":
		return tr("Esc 收起面板", "Esc close panel")
	}
	if matches, notice := m.slashMatches(); len(matches) != 0 || notice != "" {
		if len(matches) != 0 {
			return tr("↑↓ 选择 · 选中后 Enter 补全 · Esc 收起 · Tab 模式", "↑↓ select · Enter complete selection · Esc close · Tab mode")
		}
		return tr("Esc 收起候选 · Tab 模式", "Esc close suggestions · Tab mode")
	}
	send := tr("PgUp/PgDn 滚动", "PgUp/PgDn scroll")
	if m.canCancel() {
		send = tr("Esc 取消", "Esc cancel")
	} else if m.root.TreeKind != localipc.TreeKindWorkflow && !m.sessionReadOnly() && !m.agentStartBlocked() && m.readyToWrite() && !m.busy() && m.initialModelError == "" {
		send = tr("Enter 发送", "Enter send")
		if m.chatMediaDraft() != nil {
			send = tr("Enter 核对发送", "Enter review")
		}
	}
	if m.root.TreeKind != localipc.TreeKindWorkflow {
		if m.width < 18 {
			return "F1  F9"
		}
		commands := tr("F1 命令搜索", "F1 search commands")
		if m.width < 40 {
			commands = tr("F1 命令", "F1 commands")
		}
		send = commands + "  " + m.agentControlHint() + "  " + send
	}
	if badge := m.starsBadge(); badge != "" {
		if m.root.TreeKind != localipc.TreeKindWorkflow && m.stars.badge != "" && ansi.StringWidth(send+"  "+badge) > m.width {
			return "F1 F9 " + badge
		}
		send += "  " + badge
	}
	hints := send + tr("  Ctrl+L 模型  Tab 模式  Ctrl+S 会话  Ctrl+O 输出  F5 任务  F6 待办", "  Ctrl+L model  Tab mode  Ctrl+S sessions  Ctrl+O output  F5 tasks  F6 pending")
	if m.width < 72 {
		return send + tr("  Ctrl+L 模型  Tab 模式  F6 待办  Ctrl+S 会话", "  Ctrl+L model  Tab mode  F6 pending  Ctrl+S sessions")
	}
	if m.width >= 100 {
		hints += tr("  Shift+Enter 换行  Ctrl+C 退出", "  Shift+Enter newline  Ctrl+C quit")
	}
	return hints
}
