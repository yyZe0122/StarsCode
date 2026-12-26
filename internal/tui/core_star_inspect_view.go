package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func inspectBody(text string) string {
	if starSensitive(text) {
		return "〔疑似凭据，已隐藏〕"
	}
	text = cleanCoreText(text)
	lines := strings.Split(strings.ReplaceAll(text, "\t", "    "), "\n")
	for i := range lines {
		lines[i] = connectTextLine(lines[i])
	}
	text = strings.Join(lines, "\n")
	if starSensitive(text) {
		return "〔疑似凭据，已隐藏〕"
	}
	return text
}

func (p *starInspector) bodyLines(width int) []string {
	if p.lines == nil || p.width != width {
		p.width = width
		body := p.page.items[p.focus].body
		if len(p.page.details) > 0 {
			body += "\n" + strings.Join(p.page.details, "\n")
		}
		p.lines = coreWrappedLines(inspectBody(body), width)
	}
	return p.lines
}

func (p *starInspector) hints(turnDiff bool) string {
	hint := "↑↓ 选择  Enter 查看"
	if p.expanded {
		hint = "↑↓ 滚动  Esc 返回"
	}
	switch p.method {
	case localipc.ReadTaskNotebook:
		hint += "  Tab 分区"
	case localipc.TaskHistory:
		if p.admission == 0 {
			hint += "  Tab 本次"
		} else {
			hint += "  Tab 历次"
		}
		hint += "  U 本轮用量"
	case localipc.TurnUsage, localipc.TurnDiff:
		hint += "  Tab 选轮"
	case localipc.WorkspaceDiff:
		if turnDiff {
			hint += "  Tab 轮次差异"
		}
	}
	if p.method == localipc.TaskHistory {
		if p.page.last > 0 && p.page.last < p.head {
			hint = "] 更晚  " + hint
		}
		if p.page.first > max(1, p.admission) {
			hint = "[ 更早  " + hint
		}
	} else {
		if p.page.next > 0 {
			hint = "] 下页  " + hint
		}
		if len(p.previous) > 0 {
			hint = "[ 上页  " + hint
		}
	}
	if !p.expanded {
		hint += "  Esc 返回"
	}
	return hint
}

func (m *coreModel) starInspectView(p *starInspector) (string, []string, string, string) {
	title := "只读 · " + p.key
	if p.stop != nil {
		return title, []string{ansi.Truncate(m.waitMark()+" 正在读取", m.width, "…")}, "", "Esc 返回"
	}
	turnDiff := m.client.Negotiated().Allows(localipc.TurnDiff)
	if p.problem != "" {
		hint := "R 重读  Esc 返回"
		if p.method == localipc.WorkspaceDiff && turnDiff {
			hint = "Tab 轮次差异  " + hint
		}
		return title, m.starsScrolled(m.starsWrap(p.problem), p.scroll), "", hint
	}
	title = p.page.title + " · 只读"
	if p.method != localipc.WorkspaceDiff {
		title += fmt.Sprintf(" · 截至 #%d", p.head)
	}
	title += " · " + starText(starsProject(m.stars.watch.row))
	hints := p.hints(turnDiff)
	n := len(p.page.items)
	note := starText(p.page.note)
	if n == 0 {
		return title, m.starsScrolled(m.starsWrap(p.page.empty), p.scroll), note, hints
	}
	info := fmt.Sprintf("%d/%d · %s", p.focus+1, n, note)
	if p.expanded {
		lines := p.bodyLines(m.width)
		info = fmt.Sprintf("行 %d/%d · %s", min(p.scroll, max(0, len(lines)-m.starsPage()))+1, len(lines), info)
		return title, m.starsScrolled(lines, p.scroll), info, hints
	}
	page := m.starsPage()
	first := max(0, min(p.focus-page/2, n-page))
	var lines []string
	for i := first; i < min(n, first+page); i++ {
		mark := "  "
		if p.focus == i {
			mark = "› "
		}
		label := starText(p.page.items[i].label)
		line := ansi.Truncate(mark+label, m.width, "…")
		lines = append(lines, m.connectRow(line, p.focus == i))
	}
	return title, lines, info, hints
}
