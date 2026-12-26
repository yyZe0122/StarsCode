package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func interactionName(p localipc.Pending) string {
	if p.Kind == localipc.ApprovalKind {
		return "审批 #" + p.ID
	}
	return "提问 #" + p.ID
}

func (m *coreModel) interactionHeader(card *coreInteractionCard) []string {
	kind := interactionName(card.key.Pending)
	if card.key.Kind == localipc.QuestionKind && card.detail != nil {
		if card.group != nil {
			kind += fmt.Sprintf(" · 第 %d/%d 题", card.group.index+1, len(card.group.drafts))
		}
		switch q := card.question(); {
		case q.ChoiceOnly:
			kind += " · 仅点选"
		case q.Multiple:
			kind += " · 多选"
		default:
			kind += " · 单选"
		}
	}
	path := m.interactionPath(card.key.TaskID)
	if len(path) == 0 {
		path = []string{card.key.TaskID}
	}
	for i, id := range path {
		path[i] = taskName(card.key.turn.TreeID, id)
	}
	q := &m.interactions
	header := fmt.Sprintf("%d/%d · %s\n%s", q.focus+1, len(q.cards), kind, strings.Join(path, " → "))
	if card.detail != nil {
		entry := card.detail.Lineage[len(card.detail.Lineage)-1]
		header += executionSuffix(card.key.turn.TreeID, entry.TaskID, entry.AdmissionSeq)
	}
	return m.interactionLines(header)
}

func (m *coreModel) interactionStatus(card *coreInteractionCard) string {
	switch {
	case card.unknown:
		return "run_unresolved · 应答结果未知，请重新打开会话核实"
	case card.submitted:
		return "已提交，等待 Core 更新"
	case card.group != nil && card.group.requestID != "":
		if m.answerInFlight(card) {
			return "正在核实原回执"
		}
		return "run_unresolved · 组答结果未知，按 Ctrl+R 核实原回执"
	case m.answerInFlight(card):
		return "正在提交应答"
	case m.phase == coreBlocked:
		return "会话暂不可用"
	case m.phase != coreReady:
		return "正在核实待处理项"
	case card.notice != "":
		return card.notice
	case card.detail == nil:
		return "正在读取详情"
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
	add("任务 ID " + card.key.TaskID)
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
		add("影响 · " + coreEffects(driver.Permission(*card.detail.Effects)))
		choice(0, "允许")
		choice(1, "拒绝")
		return
	}
	q := card.question()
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
	choice(len(card.selected), "手输答案")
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
	hints := "←→ 切卡 · Esc/F6 收起"
	switch {
	case !m.canEditInteraction(card):
		return hints
	case card.key.Kind == localipc.ApprovalKind:
		return hints + " · ↑↓ 选择 · Enter 确认 · PgUp/PgDn 滚动"
	}
	action := "Enter 回答"
	if card.group != nil {
		hints += " · Ctrl+P/N 上/下一题"
		action = "Enter 下一题"
		if card.group.index+1 == len(card.group.drafts) {
			action = fmt.Sprintf("Enter 回复 %d 题", len(card.group.drafts))
		}
	}
	if card.question().ChoiceOnly {
		hints += " · ↑↓ 选项"
	} else {
		hints += " · ↑↓ 选项/手输"
	}
	if card.question().Multiple {
		hints += " · Space 勾选"
	}
	return hints + " · " + action + " · PgUp/PgDn 滚动"
}
