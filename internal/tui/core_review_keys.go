package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) reviewKey(msg tea.KeyPressMsg) tea.Cmd {
	key := strings.ToLower(msg.String())
	if msg.IsRepeat && key != "up" && key != "down" && key != "pgup" && key != "pgdown" {
		return nil
	}
	m.syncReview()
	p := m.review
	back := key == "esc" || key == "left"
	if quote := p.quote; quote != nil {
		switch {
		case back:
			if p.stop != nil {
				p.stop()
				p.stop = nil
			}
			p.quote = nil
		case p.stop != nil:
		case key == "enter":
			return m.checkReviewQuote(p)
		default:
			quote.scroll = m.reviewScroll(key, quote.scroll, p.quoteLines(m.width))
		}
		return nil
	}
	if back {
		m.motion.openPanel()
		if p.expanded && !p.page.full {
			p.expanded, p.lines, p.scroll = false, nil, 0
		} else if p.parent != nil {
			return m.readReview(p.key, *p.parent)
		} else {
			m.closeReview()
			m.refresh(false)
		}
		return nil
	}
	if p.stop != nil || p.problem == reviewExpired {
		return nil
	}
	p.note = ""
	at := p.inspectPlace
	var item inspectItem
	if len(p.page.items) > 0 {
		item = p.page.items[p.focus]
	}
	switch key {
	case "r":
		// A notebook cannot be paged across heads. Git has no head cursor
		// and an obsolete entry must be selected again from a fresh list.
		switch {
		case p.method == localipc.ReadTaskNotebook && p.head != m.root.HeadSeq:
			at = inspectPlace{inspectQuery: inspectQuery{method: p.method, section: p.section, head: m.root.HeadSeq}}
		case p.method == localipc.WorkspaceDiff && p.entry != "":
			at = *p.parent
		case p.method == localipc.TurnDiff && p.head != m.root.HeadSeq:
			// Retain the project return point. The old checkpoint cursor
			// is meaningful only under the head used to select the turn.
			for at.method == localipc.TurnDiff {
				at = *at.parent
			}
			at = inspectPlace{inspectQuery: inspectQuery{method: localipc.RootTurns, section: localipc.TurnDiff, head: m.root.HeadSeq}, parent: at.parent}
		case (p.method == localipc.RootTurns || p.method == localipc.TurnRules) && p.head != m.root.HeadSeq:
			at.head, at.offset, at.focus, at.previous = m.root.HeadSeq, 0, 0, nil
		}
		return m.readReview(p.key, at)
	case "tab", "shift+tab":
		return m.reviewTab(p, item, key == "shift+tab")
	case "w":
		if p.method == localipc.WorkspaceDiff && p.allowed(m) {
			if p.entry != "" {
				at = *p.parent
			}
			if at.parent != nil && at.parent.method == localipc.WorkspaceGitSummary {
				return m.readReview(p.key, *at.parent)
			}
			return m.readReview(p.key, inspectPlace{inspectQuery: inspectQuery{method: localipc.WorkspaceGitSummary, head: p.head}, parent: &at})
		}
	}
	if p.problem != "" {
		if key == "[" && p.problem != reviewNotebookChanged && at.movePage(p.page, false) {
			return m.readReview(p.key, at)
		}
		p.scroll = m.reviewScroll(key, p.scroll, m.starsWrap(p.problem))
		return nil
	}
	switch key {
	case "q":
		if p.key == "d" {
			m.prepareReviewQuote(p)
		}
	case "enter", "right", "space":
		if p.expanded || len(p.page.items) == 0 {
			return nil
		}
		if item.open != nil && !(key == "space" && p.method == localipc.TaskHistory) {
			q := *item.open
			q.head, at.focusID = p.head, q.entry
			return m.readReview(p.key, inspectPlace{inspectQuery: q, parent: &at})
		}
		m.motion.openPanel()
		p.expanded, p.scroll = true, 0
	case "[", "]":
		if at.movePage(p.page, key == "]") {
			return m.readReview(p.key, at)
		}
	default:
		switch {
		case len(p.page.items) == 0:
			p.scroll = m.reviewScroll(key, p.scroll, m.starsWrap(p.page.empty))
		case p.expanded:
			p.scroll = m.reviewScroll(key, p.scroll, p.bodyLines(m.width))
		default:
			p.focus = starsMove(key, p.focus, len(p.page.items), m.starsPage())
			p.focusID = ""
			if q := p.page.items[p.focus].open; q != nil {
				p.focusID = q.entry
			}
		}
	}
	return nil
}

func (m *coreModel) reviewScroll(key string, pos int, lines []string) int {
	size := max(1, len(lines)-m.starsPage()+1)
	return starsMove(key, min(pos, size-1), size, m.starsPage())
}

func (m *coreModel) reviewTab(p *coreReview, item inspectItem, reverse bool) tea.Cmd {
	at := p.inspectPlace
	switch p.method {
	case localipc.TaskHistory:
		if p.admission == 0 {
			if item.admission == 0 {
				return nil
			}
			q := inspectQuery{method: p.method, head: p.head, task: p.task, run: item.run, admission: item.admission}
			return m.readReview(p.key, inspectPlace{inspectQuery: q, parent: &at})
		}
		if p.parent != nil && p.parent.method == p.method && p.parent.task == p.task {
			return m.readReview(p.key, *p.parent)
		}
		return m.readReview(p.key, inspectPlace{inspectQuery: inspectQuery{method: p.method, head: p.head, task: p.task}, parent: p.parent})
	case localipc.ReadTaskNotebook:
		q := inspectQuery{method: p.method, section: inspectSection(p.section, reverse), head: m.root.HeadSeq}
		return m.readReview(p.key, inspectPlace{inspectQuery: q})
	case localipc.WorkspaceDiff, localipc.TurnRules:
		method := localipc.TurnRules
		if p.method == localipc.WorkspaceDiff {
			method = localipc.TurnDiff
			if p.entry != "" {
				at = *p.parent
			}
			if !p.canPickTurn(m) {
				p.note = m.ui().text("单轮差异需要已打开的持久普通会话和 core 权限", "Turn diff requires an open, persistent chat and core permission.")
				return nil
			}
		} else if p.parent != nil {
			return m.readReview(p.key, *p.parent)
		}
		q := inspectQuery{method: localipc.RootTurns, head: m.root.HeadSeq, section: method}
		return m.readReview(p.key, inspectPlace{inspectQuery: q, parent: &at})
	case localipc.RootTurns:
		return m.readReview(p.key, *p.parent)
	case localipc.TurnDiff:
		for prev := p.parent; prev != nil; prev = prev.parent {
			if prev.method == localipc.WorkspaceDiff {
				return m.readReview(p.key, *prev)
			}
		}
	}
	return nil
}
