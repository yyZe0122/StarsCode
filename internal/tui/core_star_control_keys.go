package tui

import (
	"fmt"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (p *starControl) key(m *coreModel, msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if msg.IsRepeat && key != "up" && key != "down" && key != "pgup" && key != "pgdown" && key != "backspace" && key != "delete" {
		return nil
	}
	if p.receipt != nil {
		return p.receiptKey(m, key)
	}
	if !p.current(m) || p.page == "expired" {
		if key == "esc" {
			m.stars.controls.close()
		} else if key == "r" || key == "R" {
			return m.openStarsTask(m.stars.watch.row)
		}
		return nil
	}
	if key == "esc" {
		switch {
		case p.read != nil:
			m.stars.controls.close()
		case p.review != nil:
			p.review, p.armed, p.note = nil, false, ""
			p.scroll = 0
		case p.preview != nil:
			p.preview, p.scroll = nil, 0
		case p.editor != nil && p.page != "supplement":
			p.editor, p.note = nil, ""
			p.reveal(m)
		case p.media != nil:
			p.closeMedia()
			p.scroll, p.note = 0, ""
			p.reveal(m)
		case p.page == "models":
			p.show("amend")
		case p.page == "redirect" || p.page == "amend":
			p.show("menu")
		default:
			m.stars.controls.close()
		}
		return nil
	}
	if p.read != nil {
		return nil
	}
	if key == "pgup" || key == "pgdown" {
		p.move(m, key)
		return nil
	}
	if r := p.review; r != nil {
		switch key {
		case "space":
			if r.effects && !msg.IsRepeat {
				r.checked = !r.checked
				p.armed, r.second = false, false
			}
		case "t", "T":
			if _, ok := r.params.(localipc.WorkflowResolveRunParams); ok {
				r.terminate = !r.terminate
				p.armed, r.second, p.scroll = false, false, 0
			}
		case "right":
			p.armed = !r.effects || r.checked
		case "left":
			p.armed = false
		case "enter":
			if p.armed && r.terminate && !r.second {
				r.second, p.armed, p.scroll = true, false, 0
				return nil
			}
			return p.commit(m)
		default:
			p.move(m, key)
		}
		return nil
	}
	if p.preview != nil {
		return p.previewKey(m, key)
	}
	if p.editor != nil {
		if key == "enter" {
			p.finishEdit(m)
		} else {
			p.editKey(p.editor, msg)
		}
		return nil
	}
	if p.media != nil {
		p.mediaKey(m, key)
		return nil
	}
	if p.page == "interaction" {
		if key == "f6" {
			m.stars.controls.close()
			return nil
		}
		if p.card != nil {
			return p.cardKey(m, msg)
		}
		return nil
	}
	rows := p.options(m)
	if len(rows) == 0 {
		p.move(m, key)
		return nil
	}
	o := rows[p.focus]
	switch key {
	case "up", "down", "home", "end":
		p.focus = starsMove(key, p.focus, len(rows), m.starsPage())
		p.reveal(m)
	case "left", "right":
		if o.op == "target" {
			step := 1
			if key == "left" {
				step = -1
			}
			p.cycleTarget(step)
		}
	case "enter":
		return p.activate(m, o)
	}
	return nil
}

func (p *starControl) editKey(e *coreAnswerEditor, msg tea.KeyPressMsg) {
	before := *e
	switch msg.String() {
	case "ctrl+u":
		*e = coreAnswerEditor{}
	case "space":
		e.insert(" ")
	default:
		e.key(msg)
	}
	p.checkEdit(e, before)
}

func (p *starControl) finishEdit(m *coreModel) {
	text, o := p.editor.text, p.edit
	switch o.op {
	case "supplement":
		if !p.canSupplement() || !controlText(text, workflow.MaxPublicationBytes) {
			p.note = "请核对补充内容，不能含凭据或仅有空白"
			return
		}
		p.confirm(controlReview{label: "提交补充要求", params: localipc.WorkflowSupplementParams{
			Workspace: p.row.Workspace, TreeID: p.row.TreeID, ExpectedStateSeq: p.snapshot.StateSeq, Input: text,
		}, draft: p.draftKey(), detail: []string{"不打断当前执行或代答审批。收下后仍须恒星处理。", text}})
		return
	case "export":
		p.reviewExport(text)
		return
	case "input", "feedback":
		if text != "" && !controlText(text, o.max) {
			p.note = "不能含凭据或仅有空白"
			return
		}
	case "manual":
		i, _ := strconv.Atoi(o.id)
		item := p.models[i]
		provider, _, ok := driver.SplitModelRef(text)
		if !ok || !item.Manual || item.ProviderID != "" && provider != item.ProviderID || starUnsafe(text, false) || starSensitive(text) {
			p.note = "填写原连接的完整 provider/model 引用"
			return
		}
		item.Model = text
		p.model = &item
		p.show("amend")
	default:
		key := o.op + "/" + o.id
		n, err := strconv.Atoi(text)
		if text == "" {
			delete(p.limits, key)
		} else if err != nil || n <= o.old || n > o.max || text != strconv.Itoa(n) {
			p.note = fmt.Sprintf("请输入 %d–%d，留空保留原值", o.old+1, o.max)
			return
		} else {
			p.limits[key] = n
		}
	}
	p.editor, p.note = nil, ""
	p.reveal(m)
}

func (p *starControl) cardKey(m *coreModel, msg tea.KeyPressMsg) tea.Cmd {
	key, card := msg.String(), p.card
	p.note = ""
	switch key {
	case "tab", "shift+tab":
		if len(p.pending) > 1 {
			step := 1
			if key == "shift+tab" {
				step = -1
			}
			next := p.pending[(p.index+step+len(p.pending))%len(p.pending)]
			return p.fetchCard(&next)
		}
	case "ctrl+p", "ctrl+n":
		step := 1
		if key == "ctrl+p" {
			step = -1
		}
		if card.group != nil {
			card.showQuestion(max(0, min(len(card.group.drafts)-1, card.group.index+step)))
		} else if p.gate != nil && len(p.gate.Inputs) > 0 {
			p.input = (p.input + step + len(p.gate.Inputs)) % len(p.gate.Inputs)
			card.choice = -1
			p.reveal(m)
			break
		}
		p.scroll = 0
	case "up", "down":
		last := len(card.selected)
		if card.key.Kind == localipc.ApprovalKind {
			if msg.IsRepeat {
				return nil
			}
			last = 1
		} else if card.question().ChoiceOnly {
			last--
		}
		if card.choice < 0 && card.key.Kind == localipc.ApprovalKind && key == "down" {
			card.choice = 1
		} else if card.choice < 0 {
			card.choice = 0
		} else {
			card.choice = starsMove(key, card.choice, last+1, 1)
		}
		if card.choice < len(card.selected) {
			card.chosen = card.choice
		}
		p.reveal(m)
	case "space":
		if card.manuallyFocused() {
			p.editKey(&card.editor, msg)
		} else if card.key.Kind == localipc.QuestionKind && card.question().Multiple && card.choice >= 0 {
			card.selected[card.choice] = !card.selected[card.choice]
		}
	case "enter":
		if card.key.Kind == localipc.ApprovalKind {
			p.approve(m)
		} else {
			p.answer()
		}
	default:
		if card.manuallyFocused() {
			p.editKey(&card.editor, msg)
			p.reveal(m)
			return nil
		}
		if p.gate == nil {
			return nil
		}
		switch key {
		case "e", "E":
			card.choice = 1
			p.scroll = 0
			p.editor = m.stars.controls.draft(p.feedbackKey())
			p.edit = controlOption{op: "feedback", label: "拒绝时附返工意见", max: 8 << 10}
		case "m", "M":
			return p.previewMedia(m)
		case "p", "P":
			if len(p.gate.Inputs) > 0 {
				return p.previewInput(0, "")
			}
		}
	}
	return nil
}

func (p *starControl) previewKey(m *coreModel, key string) tea.Cmd {
	d := p.preview.Diff
	switch key {
	case "n", "N":
		if d.NextOffset != 0 {
			return p.previewInput(d.NextOffset, "")
		}
	case "r", "R":
		return p.previewInput(0, "")
	case "tab", "shift+tab":
		if len(d.Entries) > 0 {
			step := 1
			if key == "shift+tab" {
				step = -1
			}
			p.focus = (p.focus + step + len(d.Entries)) % len(d.Entries)
			p.reveal(m)
		}
	case "enter":
		if len(d.Entries) > 0 && d.Entries[p.focus].EntryID != "" {
			return p.previewInput(d.Offset, d.Entries[p.focus].EntryID)
		}
	default:
		p.move(m, key)
	}
	return nil
}
