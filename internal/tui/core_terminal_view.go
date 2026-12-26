package tui

import (
	"cmp"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type terminalScreen struct {
	title, scope, empty, hints string
	rows                       []inspectItem
	body                       string
}

func (p *terminalPanel) screen(m *coreModel) terminalScreen {
	tr := m.ui().text
	if !p.current(m) {
		s := terminalScreen{title: tr("终端工具", "Terminal tools"), body: tr("连接、会话或权限已变化，或此模式不支持该工具。\n请重新打开核对。", "The connection, session or permissions changed, or this mode does not support the tool.\nReopen it to check.")}
		if len(m.terminal.pending) > 0 {
			s.body += tr("\n工作树请求仍锁定，恢复连接后从工作树面板核实。", "\nWorktree requests remain locked. Reconnect and verify them in Worktrees.")
		}
		if m.client.Disconnected() && m.cfg.Redial != nil {
			s.hints = tr("R 重连", "R reconnect")
		}
		return s
	}
	if r := p.confirm; r != nil {
		hints := tr("→ 准备确认  ↑↓ 滚动", "→ select confirm  ↑↓ scroll")
		if r.armed {
			hints = tr("Enter 确认  ← 撤回确认", "Enter confirm  ← deselect")
		}
		return terminalScreen{title: r.title, scope: tr("核对目标、范围和风险", "Review target, scope and risks"), body: r.body, hints: hints}
	}
	if p.edit != "" {
		return terminalScreen{title: p.edit, scope: tr("单行输入", "Single line"), body: p.editor.text[:p.editor.cursor] + "│" + p.editor.text[p.editor.cursor:], hints: tr("Enter 完成  Ctrl+U 清空", "Enter done  Ctrl+U clear")}
	}
	if p.read != nil {
		return terminalScreen{title: tr("终端工具", "Terminal tools"), body: m.waitMark() + " " + p.read.label, hints: tr("正在读取", "Loading")}
	}
	var s terminalScreen
	switch p.mode {
	case "logs":
		s = p.logScreen()
	case "usage", "turns", "models":
		s = p.usageScreen()
	case "quota":
		s = p.quotaScreen()
	default:
		s = p.treeScreen(m)
	}
	if p.help {
		s.body = s.scope + "\n" + s.hints + tr("\n↑↓ 选择或滚动  PgUp/PgDn 翻屏\nHome/End 首尾  Esc 逐层返回", "\n↑↓ select or scroll  PgUp/PgDn page\nHome/End first/last  Esc back one level")
		if p.note != "" {
			s.body += "\n" + starText(p.note)
		}
		s.scope, s.hints = tr("快捷键", "Shortcuts"), tr("↑↓ 滚动", "↑↓ scroll")
	} else if p.detail && p.focus < len(s.rows) {
		s.body = s.rows[p.focus].body
		s.hints = tr("↑↓ 滚动  PgUp/PgDn 翻屏", "↑↓ scroll  PgUp/PgDn page")
	} else if len(s.rows) == 0 && s.body == "" {
		s.body = cmp.Or(p.note, s.empty, tr("暂无内容", "No content"))
	}
	return s
}

func terminalLines(text string, width int) []string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = starText(line)
	}
	return coreWrappedLines(strings.Join(lines, "\n"), width)
}

func (p *terminalPanel) navigate(m *coreModel, key string) bool {
	step := m.starsPage()
	delta := 0
	switch key {
	case "up":
		delta = -1
	case "down":
		delta = 1
	case "pgup":
		delta = -step
	case "pgdown":
		delta = step
	case "home", "end":
	default:
		return false
	}
	s := p.screen(m)
	pos, last := &p.focus, len(s.rows)-1
	if s.body != "" {
		pos, last = &p.scroll, len(terminalLines(s.body, m.width))-step
	}
	n := *pos + delta
	if key == "home" {
		n = 0
	}
	if key == "end" {
		n = last
	}
	next := max(0, min(n, last))
	if s.body == "" && p.focus != next && p.mode == "receipts" {
		p.watching, p.note = nil, ""
	}
	*pos = next
	return true
}

func (m *coreModel) terminalView() tea.View {
	tr := m.ui().text
	p := m.terminal.panel
	s := p.screen(m)
	clip := func(v string) string { return ansi.Truncate(starText(v), m.width, "…") }
	note := p.note
	if !p.current(m) {
		note = ""
	}
	body := make([]string, 0, m.starsPage())
	info := ""
	switch {
	case s.body != "":
		lines := terminalLines(s.body, m.width)
		start := min(p.scroll, max(0, len(lines)-m.starsPage()))
		if p.edit != "" && p.current(m) {
			before := terminalLines(p.editor.text[:p.editor.cursor]+"│", m.width)
			start = min(len(lines)-1, max(0, len(before)-m.starsPage()))
		}
		body = append(body, lines[start:min(len(lines), start+m.starsPage())]...)
		info = fmt.Sprintf(tr("行 %d–%d / %d", "Lines %d–%d / %d"), start+1, start+len(body), len(lines))
	default:
		n := len(s.rows)
		start := max(0, min(p.focus-m.starsPage()/2, n-m.starsPage()))
		for i := start; i < min(n, start+m.starsPage()); i++ {
			mark := "  "
			if i == p.focus {
				mark = "› "
			}
			body = append(body, m.connectRow(clip(mark+starText(s.rows[i].label)), i == p.focus))
		}
		info = fmt.Sprintf(tr("%d/%d  ↑↓ 选择", "%d/%d  ↑↓ select"), p.focus+1, n)
	}
	for len(body) < m.starsPage() {
		body = append(body, "")
	}
	hints := tr("Esc 返回  ", "Esc back  ") + s.hints
	if p.confirm != nil {
		hints = s.hints + tr("  Esc 返回", "  Esc back")
	} else if p.edit == "" && p.read == nil && p.current(m) {
		hints = "Esc  ?  " + s.hints
	}
	lines := []string{m.panelTitle(clip(s.title)), clip(s.scope)}
	lines = append(lines, body...)
	if m.height >= 6 {
		lines = append(lines, muted.Render(clip(info)))
	}
	lines = append(lines, caution.Render(clip(note)), accent.Render(clip(hints)))
	if m.height < 5 {
		lines = []string{body[0], clip(hints), clip(note), clip(s.title)}
	}
	content := strings.Join(lines[:min(m.height, len(lines))], "\n")
	if m.motion.plain {
		content = ansi.Strip(content)
	}
	v := tea.NewView(content)
	v.AltScreen, v.KeyboardEnhancements.ReportEventTypes = true, true
	return v
}
