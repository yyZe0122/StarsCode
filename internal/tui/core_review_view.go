package tui

import (
	"cmp"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

var reviewCompactHints = strings.NewReplacer(
	"  ", " ", "Esc 返回", "Esc", "Esc back", "Esc", "Enter 查看", "Enter", "Enter view", "Enter", "↑↓ 选择", "↑↓", "↑↓ select", "↑↓", "↑↓ 滚动", "↑↓", "↑↓ scroll", "↑↓", "R 重读", "R", "R reload", "R",
)

func (p *coreReview) quoteLines(width int) []string {
	target := p.target.turn.TreeID
	if target == "" {
		target = p.lang.text("新会话", "New session")
	}
	return coreWrappedLines(p.lang.text("普通草稿 · ", "Chat draft · ")+target+p.lang.text("\n项目 ", "\nProject ")+starText(p.target.workspace)+
		p.lang.text("\n仅追加以下文字，不发送。草稿可能以明文保存，请核对敏感内容。\n\n", "\nAppend only the text below without sending. Drafts may be saved as plain text. Check for sensitive content.\n\n")+p.quote.text, width)
}

func (m *coreModel) reviewView() tea.View {
	p := m.review
	title, scope, info, note, hints := m.ui().text("审阅", "Review"), "", "", "", m.ui().text("Esc 返回", "Esc back")
	var body []string
	switch {
	case !p.current(m) || p.problem == "" && !p.allowed(m):
		body = m.starsScrolled(m.starsWrap(m.ui().text(reviewExpired, "Connection, permissions or session changed. Review cleared. Esc back and reopen.")), 0)
	case p.method == localipc.ReadTaskNotebook && p.head != m.root.HeadSeq:
		body = m.starsScrolled(m.starsWrap(m.ui().text(reviewNotebookChanged, "Session updated. R to reload this section from the first page.")), p.scroll)
		hints = m.ui().text("R 重新核对  Esc 返回", "R recheck  Esc back")
	case p.stop != nil:
		body = m.starsWrap(m.waitMark() + m.ui().text(" 正在读取", " Loading"))
		if p.quote != nil {
			body = m.starsWrap(m.ui().text("正在核对原补丁和草稿归属", "Verifying original patch and draft target"))
		}
		hints = m.ui().text("Esc 取消", "Esc cancel")
	case p.quote != nil:
		title, scope = m.ui().text("引用到普通草稿", "Quote in chat draft"), m.ui().text("核对仓库、分组、文件与行号", "Review repository, group, file and line numbers")
		body = m.starsScrolled(p.quoteLines(m.width), p.quote.scroll)
		note, hints = m.ui().text("只追加，不发送", "Append only, no send"), m.ui().text("Esc 取消  Enter 核对并追加  ↑↓ 滚动", "Esc cancel  Enter verify and append  ↑↓ scroll")
	case p.problem != "":
		body = m.starsScrolled(m.starsWrap(p.problem), p.scroll)
		hints = m.ui().text("Esc 返回  R 重查", "Esc back  R retry")
		if p.canPickTurn(m) {
			hints = m.ui().text("Tab 单轮差异  ", "Tab turn diff  ") + hints
		}
	default:
		title, scope = p.reviewTitle()
		note, hints = cmp.Or(p.note, p.page.note), p.reviewHints(m)
		if len(p.rows) > 0 && p.note == "" && p.canQuote(m) {
			note = m.ui().text("↑↓ 选择文本行 · Q 引用到普通草稿", "↑↓ select text · Q quote in chat draft")
		}
		body, info = p.reviewBody(m)
	}
	clip := func(s string) string { return ansi.Truncate(starText(s), m.width, "…") }
	lines := []string{m.panelTitle(clip(title)), clip(scope)}
	lines = append(lines, body...)
	for len(lines) < m.height-3 {
		lines = append(lines, "")
	}
	if m.height >= 6 {
		lines = append(lines, muted.Render(clip(info)))
	}
	if m.width < 50 {
		hints = reviewCompactHints.Replace(hints)
	}
	lines = append(lines, caution.Render(clip(note)), accent.Render(clip(hints)))
	if m.height < 5 {
		lines = append(lines[:0], m.starsScrolled(body, 0)...)
		lines = append(lines, accent.Render(clip(hints)), clip(title), clip(note))
	}
	content := strings.Join(lines[:min(m.height, len(lines))], "\n")
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	v := tea.NewView(content)
	v.AltScreen, v.KeyboardEnhancements.ReportEventTypes = true, true
	return v
}

func (p *coreReview) reviewTitle() (string, string) {
	title := p.page.title
	scope := fmt.Sprintf(p.lang.text("截至 #%d", "Through #%d"), p.head)
	switch p.method {
	case localipc.WorkspaceDiff:
		scope = p.lang.text("含任务前已有改动，不能归因于某一轮", "Includes pre-existing changes, not attributable to one turn")
		title = "Git · " + p.section + " · " + title
		if p.patch.text != "" {
			scope = p.lang.gitGroup(p.patch.group) + " · " + p.patch.entry.Path
		}
	case localipc.WorkspaceGitSummary:
		scope = p.target.workspace
	case localipc.TaskHistory, localipc.HistoryInputRead:
		scope += " · " + p.lang.taskName(p.target.turn.TreeID, p.task) + " · " + p.task
	case localipc.TurnRules:
		scope = fmt.Sprintf(p.lang.text("起始范围截至 #%d · %s", "Start range through #%d · %s"), p.head, p.run)
	case localipc.TurnDiff:
		scope += " · " + p.run
	case localipc.ReadTaskNotebook:
		title = p.lang.text("任务记录 · ", "Task notebook · ") + title
		scope += " · " + p.target.turn.TreeID
	}
	if p.target.archived != "" {
		title = p.lang.text("归档只读 · ", "Archived, read only · ") + title
	}
	return title, scope
}

func (p *coreReview) reviewBody(m *coreModel) ([]string, string) {
	n := len(p.page.items)
	if n == 0 {
		return m.starsScrolled(m.starsWrap(p.page.empty), p.scroll), ""
	}
	info := fmt.Sprintf("%d/%d", p.focus+1, n)
	if p.expanded {
		lines := p.bodyLines(m.width)
		info = fmt.Sprintf(p.lang.text("行 %d/%d · %s", "Line %d/%d · %s"), min(p.scroll, max(0, len(lines)-m.starsPage()))+1, len(lines), info)
		return m.starsScrolled(lines, p.scroll), info
	}
	start := max(0, min(p.focus-m.starsPage()/2, n-m.starsPage()))
	var body []string
	for i := start; i < min(n, start+m.starsPage()); i++ {
		item := p.page.items[i]
		mark := "  "
		if i == p.focus {
			mark = "› "
			if item.run != "" {
				info += fmt.Sprintf(p.lang.text(" · 执行 #%d · %s", " · Execution #%d · %s"), item.admission, item.run)
			}
		}
		line := ansi.Truncate(mark+starText(item.label), m.width, "…")
		body = append(body, m.connectRow(line, i == p.focus))
	}
	return body, info
}

func (p *coreReview) canPickTurn(m *coreModel) bool {
	return p.method == localipc.WorkspaceDiff && p.target.turn.TreeID != "" && m.cfg.Persistent &&
		m.client.Negotiated().Allows(localipc.TurnDiff) && m.client.Negotiated().Allows(localipc.RootTurns)
}

func (p *coreReview) reviewHints(m *coreModel) string {
	var actions []string
	if p.method == localipc.TaskHistory {
		if p.page.first > max(1, p.admission) {
			actions = append(actions, p.lang.text("[ 更早", "[ older"))
		}
		if p.page.last > 0 && p.page.last < p.head {
			actions = append(actions, p.lang.text("] 更晚", "] newer"))
		}
	} else {
		if len(p.previous) > 0 {
			actions = append(actions, p.lang.text("[ 上页", "[ previous"))
		}
		if p.page.next > 0 {
			actions = append(actions, p.lang.text("] 下页", "] next"))
		}
	}
	switch p.method {
	case localipc.ReadTaskNotebook:
		actions = append(actions, p.lang.text("Tab 分区", "Tab section"))
	case localipc.TaskHistory:
		if p.admission == 0 {
			actions = append(actions, p.lang.text("Tab 本次", "Tab this run"))
		} else {
			actions = append(actions, p.lang.text("Tab 历次", "Tab all runs"))
		}
	case localipc.TurnRules:
		actions = append(actions, p.lang.text("Tab 选轮", "Tab choose turn"))
	case localipc.WorkspaceDiff:
		if p.reference() != "" && p.canQuote(m) {
			actions = append(actions, p.lang.text("Q 引用", "Q quote"))
		}
		if p.canPickTurn(m) {
			actions = append(actions, p.lang.text("Tab 单轮", "Tab turn"))
		}
		actions = append(actions, p.lang.text("W 仓库", "W repo"))
	case localipc.TurnDiff:
		actions = append(actions, p.lang.text("Tab 项目", "Tab project"))
	}
	actions = append(actions, p.lang.text("Esc 返回", "Esc back"))
	if !p.expanded && len(p.page.items) > 0 {
		actions = append(actions, p.lang.text("↑↓ 选择", "↑↓ select"), p.lang.text("Enter 查看", "Enter view"))
		if p.method == localipc.TaskHistory && p.page.items[p.focus].open != nil {
			actions = append(actions, p.lang.text("空格 详情", "Space details"))
		}
	} else {
		actions = append(actions, p.lang.text("↑↓ 滚动", "↑↓ scroll"))
	}
	return strings.Join(append(actions, p.lang.text("R 重读", "R reload")), "  ")
}
