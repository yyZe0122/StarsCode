package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (p *starGraph) paste(m *coreModel, text string) {
	if !p.current(m) || p.form == nil || p.form.editor == nil || p.job != nil || p.locked() {
		return
	}
	if !connectLine(text) || len(p.form.editor.text)+len(text) > workflow.MaxWorkflowBytes {
		p.notice = "仅接受单行文本，整图最多 128 KiB"
		return
	}
	p.form.editor.insert(text)
	p.notice = ""
}

func (p *starGraph) key(m *coreModel, msg tea.KeyPressMsg) tea.Cmd {
	if !p.current(m) {
		p.close()
		return nil
	}
	if p.role != nil {
		return nil
	}
	key := strings.ToLower(msg.String())
	if msg.Text != "" && (msg.Mod == 0 || msg.Mod == tea.ModShift) {
		key = strings.ToLower(msg.Text)
	}
	if p.job != nil {
		if key == "esc" {
			if p.locked() {
				p.close()
			} else {
				p.job.stop()
				p.job = nil
				p.notice = "已取消读取"
			}
		}
		return nil
	}
	if p.form != nil && p.form.editor != nil {
		p.notice = ""
		p.formKey(msg)
		return nil
	}
	if msg.IsRepeat && key != "up" && key != "down" && key != "pgup" && key != "pgdown" {
		return nil
	}
	if key == "pgup" || key == "pgdown" || key == "ctrl+up" || key == "ctrl+down" {
		delta := max(1, m.height/3)
		if key == "ctrl+up" || key == "ctrl+down" {
			delta = 1
		}
		if key == "pgup" || key == "ctrl+up" {
			delta = -delta
		}
		p.scroll += delta
		return nil
	}
	if p.locked() {
		if p.confirm == "verify" {
			return p.confirmKey(m, key)
		}
		switch key {
		case "esc":
			p.close()
		case "ctrl+r", "enter":
			return p.checkReceipt(m)
		case "v":
			if p.client.Negotiated().Allows(localipc.WorkflowGet) && p.client.Negotiated().Allows(p.edit.Key().Method) {
				p.confirm, p.armed, p.scroll = "verify", false, 0
			}
		}
		return nil
	}
	if p.confirm != "" {
		return p.confirmKey(m, key)
	}
	if !p.client.Negotiated().Allows(localipc.WorkflowGet) {
		if key == "esc" {
			p.close()
		}
		return nil
	}
	if p.page == "versions" || p.page == "help" {
		switch key {
		case "esc", "?":
			p.root()
		case "home":
			p.scroll = 0
		case "up":
			p.scroll = max(0, p.scroll-1)
		case "down":
			p.scroll++
		}
		return nil
	}
	p.notice, p.scroll = "", 0
	if p.form != nil {
		p.formKey(msg)
		return nil
	}
	if key == "esc" {
		if p.page != "" {
			p.root()
		} else if p.dirty() && (p.base != nil || len(p.undo) > 0) {
			p.confirm = "discard"
		} else {
			p.close()
		}
		return nil
	}
	focus, count := &p.cursor, p.size()
	switch p.page {
	case "roles":
		focus, count = &p.focus, len(p.roles)
	case "ports":
		n := p.graph.Nodes[p.cursor]
		focus, count = &p.focus, len(n.Inputs)+len(n.Outputs)
	case "models":
		focus, count = &p.focus, len(p.models)
	}
	switch key {
	case "up", "shift+tab":
		*focus = max(0, *focus-1)
		return nil
	case "down", "tab":
		*focus = max(0, min(*focus+1, count-1))
		return nil
	case "home":
		*focus = 0
		return nil
	case "end":
		*focus = max(0, count-1)
		return nil
	}
	switch p.page {
	case "roles":
		switch key {
		case "enter":
			return p.roleAction(m, "bind")
		case "c":
			return p.roleAction(m, "copy")
		case "e":
			return p.roleAction(m, "edit")
		case "n", "+":
			return p.roleAction(m, "create")
		}
		return nil
	case "models":
		if key == "enter" {
			w := cloneStarGraph(p.graph)
			w.Nodes[p.cursor].Model = p.models[p.focus]
			p.apply(w, p.cursor)
		}
		return nil
	case "ports":
		switch key {
		case "+":
			p.portForm(-1)
		case "e", "enter":
			if count > 0 {
				p.portForm(p.focus)
			}
		case "delete":
			if count > 0 {
				p.confirm = "remove"
			}
		}
		return nil
	}
	switch key {
	case "?":
		p.page = "help"
	case "alt+left", "alt+right", "alt+up", "alt+down":
		p.moveNode(key)
	case "g", "f2":
		p.settings()
	case "+":
		p.nodeForm(-1)
	case "e", "enter":
		switch {
		case p.nodeSelected():
			p.nodeForm(p.cursor)
		case p.cursor < len(p.graph.Nodes)+len(p.graph.Edges):
			p.edgeForm(p.cursor - len(p.graph.Nodes))
		case count == 0:
			p.settings()
		default:
			p.notice = "T 移除终点标记"
		}
	case "l":
		p.edgeForm(-1)
	case "p", "r", "m":
		if !p.nodeSelected() {
			p.notice = "请先选中节点"
			return nil
		}
		if key == "p" {
			p.page, p.focus = "ports", 0
			return nil
		}
		if p.graph.Nodes[p.cursor].Kind == workflow.HumanGate {
			p.notice = "人工门不使用角色或模型"
			return nil
		}
		if key == "r" {
			return p.chooseRole(m)
		}
		return p.chooseModel(m)
	case "t":
		p.terminal()
	case "v":
		return p.validate(m)
	case "delete":
		if count > 0 {
			p.confirm = "remove"
		}
	case "ctrl+z":
		if i := len(p.undo) - 1; i >= 0 {
			p.starGraphDraft = p.undo[i]
			p.undo[i] = starGraphDraft{}
			p.undo = p.undo[:i]
			p.notice = "已撤销上一步草稿修改"
		} else {
			p.notice = "没有可撤销的草稿修改"
		}
	case "ctrl+s":
		p.review(m, localipc.WorkflowSave)
	case "a":
		if p.graph.State == workflow.Archived {
			p.review(m, localipc.WorkflowSave)
		} else {
			p.review(m, localipc.WorkflowArchive)
		}
	case "d":
		p.review(m, localipc.WorkflowDelete)
	case "f5":
		return p.versions(m, false)
	}
	return nil
}

func (p *starGraph) confirmKey(m *coreModel, key string) tea.Cmd {
	switch key {
	case "esc":
		p.confirm, p.armed, p.scroll = "", false, 0
	case "right":
		p.armed = true
	case "left":
		p.armed = false
	case "up":
		p.scroll = max(0, p.scroll-1)
	case "down":
		p.scroll++
	case "enter":
		if !p.armed {
			return nil
		}
		method := p.confirm
		p.confirm, p.armed, p.scroll = "", false, 0
		switch method {
		case "verify":
			p.edit = nil
			p.notice = "已人工核对该笔请求，未重发 · F5 查看原层与生效版"
		case "discard":
			p.close()
		case "remove":
			p.remove()
		case localipc.WorkflowDelete:
			return p.checkDelete(m)
		default:
			return p.submit(m, method)
		}
	}
	return nil
}
