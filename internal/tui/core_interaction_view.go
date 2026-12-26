package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func interactionName(p localipc.Pending) string {
	return uiLanguage(false).interactionName(p)
}

func (l uiLanguage) interactionName(p localipc.Pending) string {
	if p.Kind == localipc.ApprovalKind {
		return l.text("审批 #", "Approval #") + p.ID
	}
	return l.text("提问 #", "Question #") + p.ID
}

func (m *coreModel) interactionHeader(card *coreInteractionCard) []string {
	kind := m.ui().interactionName(card.key.Pending)
	if card.key.Kind == localipc.QuestionKind && card.detail != nil {
		if card.group != nil {
			kind += fmt.Sprintf(m.ui().text(" · 第 %d/%d 题", " · Question %d/%d"), card.group.index+1, len(card.group.drafts))
		}
		switch q := card.question(); {
		case q.ChoiceOnly:
			kind += m.ui().text(" · 仅点选", " · Choices only")
		case q.Multiple:
			kind += m.ui().text(" · 多选", " · Multiple choice")
		default:
			kind += m.ui().text(" · 单选", " · Single choice")
		}
	}
	path := m.interactionPath(card.key.TaskID)
	if len(path) == 0 {
		path = []string{card.key.TaskID}
	}
	for i, id := range path {
		path[i] = m.ui().taskName(card.key.turn.TreeID, id)
	}
	q := &m.interactions
	header := fmt.Sprintf("%d/%d · %s\n%s", q.focus+1, len(q.cards), kind, strings.Join(path, " → "))
	if card.detail != nil {
		entry := card.detail.Lineage[len(card.detail.Lineage)-1]
		header += m.ui().executionSuffix(card.key.turn.TreeID, entry.TaskID, entry.AdmissionSeq)
	}
	return m.interactionLines(header)
}

func (m *coreModel) interactionStatus(card *coreInteractionCard) string {
	switch {
	case card.unknown:
		return m.ui().text("run_unresolved · 应答结果未知，请重新打开会话核实", "run_unresolved · Unknown answer outcome. Reopen session to verify.")
	case card.submitted:
		return m.ui().text("已提交，等待 Core 更新", "Submitted. Waiting for Core.")
	case card.group != nil && card.group.requestID != "":
		if m.answerInFlight(card) {
			return m.ui().text("正在核实原回执", "Verifying original receipt")
		}
		return m.ui().text("run_unresolved · 组答结果未知，按 Ctrl+R 核实原回执", "run_unresolved · Group outcome unknown. Ctrl+R for original receipt.")
	case m.answerInFlight(card):
		return m.ui().text("正在提交应答", "Submitting answer")
	case m.agentInteractionLock(card.key) != nil:
		return m.ui().text("run_unresolved · 应答结果未知 · Ctrl+R 只查原回执，或 F9 → V 逐笔核实", "run_unresolved · Unknown answer outcome · Ctrl+R check receipt only, F9 → V verify manually")
	case m.phase == coreBlocked:
		return m.ui().text("会话暂不可用", "Session temporarily unavailable")
	case m.phase != coreReady:
		return m.ui().text("正在核实待处理项", "Verifying pending item")
	case card.notice != "":
		return card.notice
	case card.detail == nil:
		return m.ui().text("正在读取详情", "Loading details")
	default:
		return ""
	}
}

func (m *coreModel) interactionLines(s string) []string {
	return strings.Split(ansi.Hardwrap(cleanCoreText(s), m.width, true), "\n")
}

func (m *coreModel) interactionRows(card *coreInteractionCard) (rows []string, first, end int) {
	first, end = -1, -1
	if card.detail == nil || m.phase != coreReady {
		return
	}
	add := func(s string) { rows = append(rows, m.interactionLines(s)...) }
	add(m.ui().text("任务 ID ", "Task ID ") + card.key.TaskID)
	choice := func(i int, label string) {
		prefix := "  "
		if i == card.choice {
			first = len(rows)
			prefix = "› "
		}
		add(prefix + label)
		if i == card.choice {
			end = len(rows)
		}
	}
	if card.key.Kind == localipc.ApprovalKind {
		add(card.detail.Summary)
		add(m.ui().text("影响 · ", "Effects · ") + m.ui().coreEffects(driver.Permission(*card.detail.Effects)))
		if m.root.TreeKind != localipc.TreeKindWorkflow {
			add(m.ui().text("仅授权本项。允许后操作可立即执行，无法撤销已有影响。", "Approve only this action. Execution may start immediately. Existing effects cannot be undone."))
		}
		choice(0, m.ui().text("允许", "Allow"))
		choice(1, m.ui().text("拒绝", "Deny"))
		return
	}
	q := card.question()
	if card.group == nil && m.root.TreeKind != localipc.TreeKindWorkflow {
		add(m.ui().text("仅回复本题。答案将交给发起任务，后续执行可能产生费用。", "Answer only this question. The requesting task receives your answer. Further execution may incur charges."))
	}
	add(q.Question)
	for i, option := range q.Options {
		mark := "○"
		if q.Multiple {
			mark = "☐"
			if card.selected[i] {
				mark = "☑"
			}
		} else if i == card.choice {
			mark = "●"
		}
		label := mark + " " + option
		if len(q.Descriptions) != 0 && q.Descriptions[i] != "" {
			label += "\n    " + q.Descriptions[i]
		}
		choice(i, label)
	}
	if q.ChoiceOnly {
		return
	}
	choice(len(card.selected), m.ui().text("手输答案", "Type answer"))
	if card.manuallyFocused() {
		rows = append(rows, coreAnswerEditorText(card.editor, m.width))
		end = len(rows)
	} else if draft := card.editor.text; draft != "" {
		rows = append(rows, ansi.Truncate(cleanCoreText(answerLine.Replace(draft)), m.width, "…"))
	}
	return
}

var answerLine = strings.NewReplacer("\n", "↵", "\t", "⇥", "\r", "␍")

func coreAnswerEditorText(editor coreAnswerEditor, width int) string {
	before := cleanCoreText(answerLine.Replace(editor.text[:editor.cursor]))
	after := cleanCoreText(answerLine.Replace(editor.text[editor.cursor:]))
	start := max(0, ansi.StringWidth(before)-width+4)
	before = ansi.TruncateLeft(before, start, "…")
	return "  " + ansi.Truncate(before+"▏"+after, width-2, "…")
}

func coreEffects(effects driver.Permission) string {
	return uiLanguage(false).coreEffects(effects)
}

func (l uiLanguage) coreEffects(effects driver.Permission) string {
	var names []string
	for _, effect := range []struct {
		bit   driver.Permission
		label string
	}{
		{driver.FileWrite, l.text("写入文件", "Write files")}, {driver.Shell, l.text("执行命令", "Run commands")},
		{driver.MCP, l.text("调用 MCP", "Call MCP")}, {driver.Task, l.text("分派子任务", "Delegate subtasks")},
	} {
		if effects&effect.bit != 0 {
			names = append(names, effect.label)
		}
	}
	if unknown := effects &^ driver.AllEffects; unknown != 0 {
		names = append(names, fmt.Sprintf(l.text("未知影响 0x%x", "Unknown effects 0x%x"), unknown))
	}
	if len(names) == 0 {
		return l.text("无", "None")
	}
	return strings.Join(names, l.text("、", ", "))
}

func (m *coreModel) interactionPage(card *coreInteractionCard) int {
	budget := m.outputAndPanelHeight() - 1 - len(m.interactionHeader(card))
	if notice := m.interactionStatus(card); notice != "" {
		budget -= len(m.interactionLines(notice))
	}
	return max(1, budget)
}

func (m *coreModel) clampInteractionScroll(card *coreInteractionCard) {
	rows, _, _ := m.interactionRows(card)
	card.scroll = min(card.scroll, max(0, len(rows)-m.interactionPage(card)))
}

func (m *coreModel) revealInteractionChoice(card *coreInteractionCard) {
	rows, first, end := m.interactionRows(card)
	page := m.interactionPage(card)
	if first >= 0 {
		card.scroll = max(card.scroll, end-page)
		card.scroll = min(card.scroll, first, max(0, len(rows)-page))
	}
}

func (m *coreModel) interactionText() string {
	card := m.currentInteraction()
	header := m.interactionHeader(card)
	notice := m.interactionStatus(card)
	rows, first, end := m.interactionRows(card)
	page := m.interactionPage(card)
	start := min(card.scroll, max(0, len(rows)-page))
	for i := max(start, first); i < min(start+page, end); i++ {
		rows[i] = m.connectRow(rows[i], true)
	}
	lines := append(header, rows[start:min(len(rows), start+page)]...)
	if notice != "" {
		style := caution
		if card.unknown || card.notice != "" {
			style = danger
		}
		lines = append(lines, style.Render(strings.Join(m.interactionLines(notice), "\n")))
	}
	return strings.Join(lines, "\n")
}

func (m *coreModel) interactionHints() string {
	card := m.currentInteraction()
	hints := m.ui().text("←→ 切卡 · Esc/F6 收起", "←→ switch · Esc/F6 close")
	switch {
	case !m.canEditInteraction(card):
		return hints
	case card.key.Kind == localipc.ApprovalKind:
		return hints + m.ui().text(" · ↑↓ 选择 · Enter 确认 · PgUp/PgDn 滚动", " · ↑↓ select · Enter confirm · PgUp/PgDn scroll")
	}
	action := m.ui().text("Enter 回答", "Enter answer")
	if card.group != nil {
		hints += m.ui().text(" · Ctrl+P/N 上/下一题", " · Ctrl+P/N previous/next")
		action = m.ui().text("Enter 下一题", "Enter next")
		if card.group.index+1 == len(card.group.drafts) {
			action = fmt.Sprintf(m.ui().text("Enter 回复 %d 题", "Enter submit %d answers"), len(card.group.drafts))
		}
	}
	if card.question().ChoiceOnly {
		hints += m.ui().text(" · ↑↓ 选项", " · ↑↓ choices")
	} else {
		hints += m.ui().text(" · ↑↓ 选项/手输", " · ↑↓ choices/type")
	}
	if card.question().Multiple {
		hints += m.ui().text(" · Space 勾选", " · Space toggle")
	}
	return hints + " · " + action + m.ui().text(" · PgUp/PgDn 滚动", " · PgUp/PgDn scroll")
}
