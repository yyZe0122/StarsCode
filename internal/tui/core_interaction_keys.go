package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const coreAnswerLimit = driver.MaxQuestionAnswerBytes

// Keep the entered UTF-8 bytes, including pasted tabs, newlines and U+FFFD.
// The card sanitizes a separate copy when it renders this editor.
type coreAnswerEditor struct {
	text   string
	cursor int
}

func (e *coreAnswerEditor) insert(text string) {
	e.text = e.text[:e.cursor] + text + e.text[e.cursor:]
	e.cursor += len(text)
}

func (e *coreAnswerEditor) key(msg tea.KeyPressMsg) {
	pressed := msg.String()
	switch pressed {
	case "shift+enter", "ctrl+j":
		e.insert("\n")
	case "tab":
		e.insert("\t")
	case "home", "ctrl+a":
		e.cursor = 0
	case "end", "ctrl+e":
		e.cursor = len(e.text)
	case "left", "ctrl+b", "backspace":
		_, n := utf8.DecodeLastRuneInString(e.text[:e.cursor])
		if pressed == "backspace" {
			e.text = e.text[:e.cursor-n] + e.text[e.cursor:]
		}
		e.cursor -= n
	case "right", "ctrl+f", "delete":
		_, n := utf8.DecodeRuneInString(e.text[e.cursor:])
		if pressed == "delete" {
			e.text = e.text[:e.cursor] + e.text[e.cursor+n:]
		} else {
			e.cursor += n
		}
	default:
		e.insert(msg.Text)
	}
}

func (c *coreInteractionCard) manuallyFocused() bool {
	return c.key.Kind == localipc.QuestionKind && c.detail != nil && !c.question().ChoiceOnly && c.choice == len(c.selected)
}

func (m *coreModel) answerInFlight(card *coreInteractionCard) bool {
	return m.work != nil && m.work.kind == coreAnswer &&
		(m.work.answer == card.key || card.group != nil && card.group == m.work.group)
}

func (m *coreModel) canEditInteraction(card *coreInteractionCard) bool {
	return m.phase == coreReady && card.detail != nil && !card.submitted && !card.unknown && !m.answerInFlight(card) &&
		m.agentInteractionLock(card.key) == nil &&
		(card.group == nil || card.group.requestID == "" && card.group.key.instance == m.client.Negotiated().InstanceID)
}

func (m *coreModel) interactionKey(msg tea.KeyPressMsg) tea.Cmd {
	q := &m.interactions
	card := m.currentInteraction()
	pressed := msg.String()
	switch pressed {
	case "ctrl+r":
		if !msg.IsRepeat && card.group != nil && card.group.requestID != "" {
			return m.verifyQuestionGroup(card)
		}
		if a := m.agentInteractionLock(card.key); !msg.IsRepeat && a != nil && !m.answerInFlight(card) {
			m.setPanel(coreNoPanel)
			p := m.newAgentPanel()
			p.showReceipt(a)
			return m.agentReceiptKey(p, pressed)
		}
		return nil
	case "left", "right":
		next := max(0, q.focus-1)
		if pressed == "right" {
			next = min(len(q.cards)-1, q.focus+1)
		}
		if next != q.focus {
			q.focus = next
			q.cards[next].retryDetail()
			m.refresh(false)
		}
		return nil
	case "pgup", "pgdown":
		if pressed == "pgup" {
			card.scroll = max(0, card.scroll-m.interactionPage(card))
		} else {
			card.scroll += m.interactionPage(card)
		}
		m.clampInteractionScroll(card)
		m.refresh(false)
		return nil
	}
	if !m.canEditInteraction(card) {
		return nil
	}
	switch pressed {
	case "ctrl+p", "ctrl+n":
		if card.group != nil && !msg.IsRepeat {
			index := card.group.index
			if pressed == "ctrl+p" {
				index = max(0, index-1)
			} else {
				index = min(index+1, len(card.group.drafts)-1)
			}
			card.showQuestion(index)
		}
	case "up", "down":
		last := len(card.selected) // The manual input is the final row.
		if card.key.Kind == localipc.ApprovalKind {
			if msg.IsRepeat {
				return nil
			}
			last = 1
		} else if card.question().ChoiceOnly {
			last--
		}
		if card.choice == -1 && card.key.Kind == localipc.QuestionKind {
			card.choice = 0
		} else if pressed == "up" {
			card.choice = max(0, card.choice-1)
		} else if card.choice == -1 {
			card.choice = last
		} else {
			card.choice = min(last, card.choice+1)
		}
		if card.key.Kind == localipc.QuestionKind && card.choice < len(card.selected) {
			card.chosen = card.choice
		}
		card.notice = ""
		m.revealInteractionChoice(card)
	case "space":
		if card.manuallyFocused() {
			card.editor.insert(" ")
			card.notice = ""
		} else if card.key.Kind == localipc.QuestionKind && card.question().Multiple && card.choice >= 0 {
			card.selected[card.choice] = !card.selected[card.choice]
			card.notice = ""
		}
	case "enter":
		return m.submitInteraction(card)
	default:
		if card.manuallyFocused() {
			before := card.editor.text
			card.editor.key(msg)
			if card.editor.text != before {
				card.notice = ""
			}
		}
	}
	m.refresh(false)
	return nil
}

func (m *coreModel) submitInteraction(card *coreInteractionCard) tea.Cmd {
	if !m.readyToWrite() || !m.supportsInteractions() || card != m.currentInteraction() || card.key.turn != m.turnView() ||
		!m.canEditInteraction(card) || !m.matchesInteraction(card, *card.detail) {
		return nil
	}
	if card.group != nil {
		return m.advanceQuestionGroup(card)
	}
	var value string
	if card.key.Kind == localipc.ApprovalKind {
		switch card.choice {
		case 0:
			value = string(driver.Allow)
		case 1:
			value = string(driver.Deny)
		default:
			card.notice = m.ui().text("请先选择允许或拒绝", "Select Allow or Deny first.")
		}
	} else {
		value = card.answer(card.question())
		switch {
		case value == "" && card.question().ChoiceOnly:
			card.notice = m.ui().text("请选择一个选项", "Select an option.")
		case value == "":
			card.notice = m.ui().text("请选择或输入答案", "Choose or enter an answer.")
		case len(value) > coreAnswerLimit || !utf8.ValidString(value):
			card.notice = m.ui().text("答案须为 UTF-8 且不超过 8192 字节", "Use UTF-8, up to 8192 bytes.")
			value = ""
		}
	}
	if value == "" {
		m.refresh(false)
		return nil
	}
	card.notice = ""
	if m.root.TreeKind != localipc.TreeKindWorkflow {
		return m.answerAgentInteraction(card, value)
	}
	k := card.key
	cmd := m.beginAgentControl(&coreWork{kind: coreAnswer, answer: k}, func(ctx context.Context, c *coreclient.Client) (*coreclient.Client, error) {
		if k.Kind == localipc.ApprovalKind {
			return c.AnswerApproval(ctx, localipc.ApprovalParams{TreeID: k.turn.TreeID, TaskID: k.TaskID, ApprovalID: k.ID, Decision: value})
		}
		return c.AnswerQuestion(ctx, localipc.QuestionParams{TreeID: k.turn.TreeID, TaskID: k.TaskID, QuestionID: k.ID, Answer: value})
	})
	m.refresh(false)
	return cmd
}

func (c *coreAnswerDraft) answer(q localipc.InteractionQuestion) string {
	if typed := c.editor.text; !q.ChoiceOnly && typed != "" {
		return typed
	}
	if !q.Multiple {
		choice := c.choice
		if choice == len(q.Options) {
			choice = c.chosen
		}
		if choice >= 0 && choice < len(q.Options) {
			return q.Options[choice]
		}
		return ""
	}
	var labels []string
	for i, label := range q.Options {
		if c.selected[i] {
			labels = append(labels, label)
		}
	}
	separator := q.AnswerSeparator
	if separator == "" {
		separator = "; "
	}
	return strings.Join(labels, separator)
}

func (m *coreModel) advanceQuestionGroup(card *coreInteractionCard) tea.Cmd {
	group := card.group
	last := len(group.drafts) - 1
	p := localipc.QuestionParams{TreeID: card.key.turn.TreeID, TaskID: card.key.TaskID, QuestionID: card.key.ID}
	for i, q := range card.detail.Questions {
		if group.index != last && i != group.index {
			continue
		}
		answer := group.drafts[i].answer(q)
		if !driver.ValidQuestionAnswer(answer) {
			card.showQuestion(i)
			switch {
			case answer != "":
				card.notice = m.ui().text("答案须为 UTF-8 且不超过 8192 字节", "Use UTF-8, up to 8192 bytes.")
			case q.ChoiceOnly:
				card.notice = m.ui().text("请选择一个选项", "Select an option.")
			default:
				card.notice = m.ui().text("请选择或输入答案", "Choose or enter an answer.")
			}
			m.refresh(false)
			return nil
		}
		p.Answers = append(p.Answers, localipc.QuestionAnswer{Key: q.Key, Answer: answer})
	}
	if group.index != last {
		card.showQuestion(group.index + 1)
		m.refresh(false)
		return nil
	}
	if !m.groupReady(card) {
		card.notice = m.ui().text("正在核实待处理项", "Verifying pending item")
		m.refresh(false)
		return nil
	}
	card.notice = ""
	cmd := m.beginAgentControl(&coreWork{kind: coreAnswer, answer: card.key, group: group}, func(ctx context.Context, c *coreclient.Client) (*coreclient.Client, error) {
		return c.AnswerQuestion(ctx, p)
	})
	m.refresh(false)
	return cmd
}

func (m *coreModel) groupReady(card *coreInteractionCard) bool {
	if m.stream == nil || m.stream.ctx.Err() != nil || m.stream.gen != m.gen {
		return false
	}
	select {
	case <-m.stream.subscribed:
	default:
		return false
	}
	return m.readyToWrite() && m.supportsInteractions() && m.root.State == "running" && !m.cancelSent &&
		!m.treeSync.needed && m.treeSync.query == nil && m.treeSync.ahead == nil && card.key.turn == m.turnView() &&
		slices.Contains(m.root.Pending, card.key.Pending) && !m.inCancelledScope(card.key.TaskID) &&
		card.group.key.instance == m.client.Negotiated().InstanceID && card == m.currentInteraction() &&
		card.detail != nil && m.matchesInteraction(card, *card.detail)
}

func (m *coreModel) verifyQuestionGroup(card *coreInteractionCard) tea.Cmd {
	if !m.groupReady(card) {
		return nil
	}
	client := m.client
	p := localipc.GetCommandReceiptParams{OriginInstance: card.group.key.instance, RequestID: card.group.requestID, Method: "answer_question"}
	return m.begin(&coreWork{kind: coreAnswer, answer: card.key, group: card.group}, func(ctx context.Context) coreWorkResult {
		receipt, err := client.GetCommandReceipt(ctx, p)
		if err != nil {
			return coreWorkResult{err: localipc.Error{RequestID: p.RequestID, Code: "run_unresolved"}}
		}
		return coreWorkResult{err: receipt.CommandReceipt.QuestionResult(p.RequestID)}
	})
}

func (m *coreModel) finishQuestionGroup(work *coreWork, err error) {
	group := work.group
	if m.questionGroups[group.key] != group {
		return // Already retired by the stream or superseded by a new instance.
	}
	code := coreErrorCode(err)
	group.requestID = ""
	if code == "run_unresolved" || code == "storage_error" || code == "request_id_conflict" || code == "not_found" {
		var problem localipc.Error
		if errors.As(err, &problem) {
			group.requestID = problem.RequestID
		}
	}
	if group.key.instance != m.client.Negotiated().InstanceID || work.answer.turn.RunParams != m.turnView().RunParams {
		if err == nil || code == "interaction_not_pending" {
			delete(m.questionGroups, group.key)
		}
		return
	}
	i := m.interactions.index(work.answer.Pending)
	if i < 0 {
		return
	}
	card := m.interactions.cards[i]
	switch {
	case err == nil || code == "interaction_not_pending":
		m.expireInteraction(work.answer.Pending)
		if err == nil {
			m.notice = m.ui().text("已提交回答", "Answers submitted")
		}
	case group.requestID != "":
		m.notice = m.ui().text("run_unresolved · 组答结果未知，按 Ctrl+R 核实原回执", "run_unresolved · Group outcome unknown. Ctrl+R for original receipt.")
	case card.group == group:
		// A definite rejection permits editing only after a fresh, matching read.
		card.detail, card.notice = nil, ""
		m.notice = m.ui().text("提交失败，请核实原题组", "Submission failed. Check the original question group.")
	}
	m.refresh(false)
}

func (m *coreModel) finishInteractionAnswer(key coreInteractionKey, err error) {
	turn, q := m.turnView(), &m.interactions
	code := coreErrorCode(err)
	if key.turn.RunParams != turn.RunParams {
		if code == "run_unresolved" {
			m.unresolved[key.turn.TreeID] = fmt.Sprintf(m.ui().text("run_unresolved · 应答结果未知（会话 %.8s…，轮次 %.8s…，%s，%s）", "run_unresolved · Answer outcome unknown (session %.8s…, turn %.8s…, %s, %s)"),
				key.turn.TreeID, key.turn.RunID, m.ui().interactionName(key.Pending), m.ui().taskName(key.turn.TreeID, key.TaskID))
		}
		return
	}
	i := q.index(key.Pending)
	if key.turn != turn {
		// A → B → A can reopen the same item before the old write settles.
		// Let an authoritative head reconcile it without applying the old receipt to this view.
		if i >= 0 && (err == nil || code == "interaction_not_pending" || code == "run_unresolved") {
			m.detach()
			m.confirm = coreRunView{}
			m.phase = coreRebuilding
			if code == "run_unresolved" {
				m.notice = m.ui().text("run_unresolved · 应答结果未知", "run_unresolved · Answer outcome unknown")
			}
			m.refresh(false)
		}
		return
	}
	switch {
	case code == "interaction_not_pending":
		m.expireInteraction(key.Pending)
		if m.root.TreeKind != localipc.TreeKindWorkflow {
			m.notice = m.ui().text("该项已失效或被其他端处理，本笔未生效", "Item expired or handled elsewhere. No change.")
		}
	case code == "run_unresolved":
		if i >= 0 {
			m.interactionUnknown(q.cards[i])
		} else {
			m.notice = m.ui().text("run_unresolved · 应答结果未知", "run_unresolved · Answer outcome unknown")
		}
	case i >= 0:
		card := q.cards[i]
		if err == nil {
			card.submitted = true
		} else {
			card.notice = err.Error()
			if m.stream == nil && m.canRedial(err) && m.phase == coreReady {
				m.phase = coreReconnecting
			}
		}
	}
	m.refresh(false)
}

func (m *coreModel) interactionUnknown(card *coreInteractionCard) {
	card.unknown = true
	m.notice = m.ui().text("run_unresolved · 应答结果未知，请重新打开会话核实", "run_unresolved · Unknown answer outcome. Reopen session to verify.")
	m.detach()
	m.phase = coreBlocked
	// Keep the unknown card visible until the user reopens the view.
	m.root.State = "run_unresolved"
	m.binding.running = false
}
