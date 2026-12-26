package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) agentControlPaste(text string) {
	p := m.agentControl.panel
	if p != nil && p.editing && p.current(m) && !m.client.Disconnected() && p.guideMatches(m) {
		m.agentControl.drafts[m.agentScope()].editor.insert(text)
		p.note = ""
	}
}

func (m *coreModel) agentControlKey(msg tea.KeyPressMsg) tea.Cmd {
	p := m.agentControl.panel
	key := strings.ToLower(msg.String())
	if msg.IsRepeat && key != "up" && key != "down" && key != "pgup" && key != "pgdown" &&
		(!p.editing || key == "enter" || key == "esc" || key == "f9") {
		return nil
	}
	if key == "esc" && p.query == nil && p.current(m) {
		switch {
		case p.manual:
			p.manual, p.restore, p.armed, p.scroll = false, false, false, 0
			return nil
		case p.editing:
			p.editing, p.note = false, m.ui().text("引导保留在内存中，尚未提交", "Guidance kept in memory. Nothing submitted.")
			return nil
		case p.review != nil && m.panelMode != coreTasksPanel:
			_, p.editing = p.review.params.(localipc.SteerTurnParams)
			p.review, p.note, p.armed, p.checked, p.scroll = nil, "", false, false, 0
			return nil
		}
	}
	if key == "esc" || key == "f9" {
		m.closeAgentControl()
		m.refresh(false)
		return nil
	}
	if !p.current(m) || p.query != nil {
		return nil
	}
	if m.client.Disconnected() {
		if key == "r" && m.cfg.Persistent && m.cfg.Redial != nil && m.stream == nil && m.work == nil && m.resume == nil {
			m.closeAgentControl()
			m.phase = coreReconnecting
			m.selectionNotice(m.ui().text("重连后按 F9 核实原回执", "After reconnecting, press F9 to verify the original receipt."))
			return m.advance()
		}
		return nil
	}
	if p.editing {
		if !p.guideMatches(m) {
			p.editing, p.note = false, m.ui().text("原目标已变，按 D 转回普通草稿", "Original target changed. D to return text to the chat draft.")
			return nil
		}
		g := m.agentControl.drafts[m.agentScope()]
		switch key {
		case "enter":
			m.reviewAgentGuide()
		case "ctrl+u":
			g.editor, p.note = coreAnswerEditor{}, ""
		default:
			g.editor.key(msg)
			p.note = ""
		}
		return nil
	}
	if key == "pgup" || key == "pgdown" || key == "home" || key == "end" || (key == "up" || key == "down") && (p.review != nil || p.receipt != nil) {
		page := max(1, m.height-3)
		last := max(0, len(m.agentControlRows(p))-page)
		switch key {
		case "home":
			p.scroll = 0
		case "end":
			p.scroll = last
		case "pgup":
			p.scroll -= page
		case "pgdown":
			p.scroll += page
		case "up":
			p.scroll--
		case "down":
			p.scroll++
		}
		p.scroll = max(0, min(last, p.scroll))
		return nil
	}
	if p.receipt != nil {
		return m.agentReceiptKey(p, key)
	}
	if p.review != nil {
		return m.agentReviewKey(p, key)
	}
	switch key {
	case "v":
		m.cycleAgentReceipt(p, 1)
	case "r":
		return m.readAgentSteers()
	case "l":
		return m.reviewAgentResolve()
	case "h":
		return m.checkAgentExecution(p.execution)
	case "up", "down":
		if key == "up" {
			p.focus = max(0, p.focus-1)
		} else if len(p.steers.Items) > 0 {
			p.focus = min(p.focus+1, len(p.steers.Items)-1)
		}
		p.scroll = 0
	case "e", "g":
		m.editAgentGuide(key == "g")
	case "d":
		if g := m.agentControl.drafts[m.agentScope()]; g != nil && !m.agentStartBlocked() && !m.sessionReadOnly() && m.root.TreeKind != localipc.TreeKindWorkflow {
			m.restoreAgentText(&agentWrite{agentScope: m.agentScope(), text: g.editor.text})
			delete(m.agentControl.drafts, m.agentScope())
			p.note = m.ui().text("已转回普通草稿，未发送", "Moved to the chat draft. Nothing sent.")
		}
	case "w", "t":
		m.reviewAgentWithdraw(key == "t")
	}
	return nil
}

func (m *coreModel) agentReviewKey(p *agentControlPanel, key string) tea.Cmd {
	r := p.review
	resolution, resolve := r.params.(localipc.ResolveRootRunParams)
	switch key {
	case "f", "c":
		if resolve {
			resolution.State, r.write.label = "failed", m.ui().text("失租裁决 · 记为失败", "Lost lease · Mark failed")
			if key == "c" {
				resolution.State, r.write.label = "cancelled", m.ui().text("失租裁决 · 记为已取消", "Lost lease · Mark cancelled")
			}
			r.params, p.checked, p.armed, p.scroll = resolution, false, false, 0
		}
	case "space":
		if resolve {
			p.checked, p.armed = !p.checked, false
		}
	case "right":
		p.armed = !resolve || p.checked
	case "left":
		p.armed = false
	case "enter":
		if !p.armed {
			return nil
		}
		p.armed = false
		switch r.params.(type) {
		case localipc.SteerTurnParams:
			if p.canGuide(m) && p.guideMatches(m) {
				return p.querySteers(m, "steer")
			}
		case localipc.WithdrawSteerParams:
			if m.readyToWrite() && !m.sessionReadOnly() {
				return p.querySteers(m, "withdraw")
			}
		case localipc.CancelTaskParams:
			if p.taskCurrent(m) {
				return p.send(m, r)
			}
		case localipc.ResolveRootRunParams:
			if p.checked && m.agentLostTarget() && m.root.HeadSeq == resolution.BaseHeadSeq && r.write.run != "" {
				resolution.Confirmed = true
				r.params = resolution
				return p.send(m, r)
			}
		}
		p.review, p.note = nil, m.ui().text("目标、权限或范围已变，未提交，请重新核实", "Target, permissions or scope changed. Nothing submitted. Verify again.")
	}
	return nil
}

func (p *agentControlPanel) showReceipt(a *agentWrite) {
	p.receipt, p.review, p.execution = a, nil, nil
	p.manual, p.restore, p.armed, p.checked, p.editing = false, false, false, false, false
	p.note, p.result, p.scroll = "", "", 0
}

func (m *coreModel) cycleAgentReceipt(p *agentControlPanel, step int) {
	var rows []*agentWrite
	for _, a := range m.agentControl.pending {
		if a.workspace == p.workspace {
			rows = append(rows, a)
		}
	}
	if len(rows) == 0 {
		p.note = m.ui().text("当前项目没有待核实的普通请求", "No unverified chat requests in this project.")
		return
	}
	p.showReceipt(rows[(slices.Index(rows, p.receipt)+step+len(rows))%len(rows)])
}

func (m *coreModel) canCheckAgentWrite(a *agentWrite) bool {
	return a != nil && a.workspace == m.cfg.Workspace && m.canReadAgentReceipt(a) && !m.client.Disconnected() &&
		(a.step == nil || !a.step.active) &&
		slices.Contains(m.agentControl.pending, a) && (m.work == nil || m.work.agentWrite != a)
}

func (m *coreModel) agentReceiptKey(p *agentControlPanel, key string) tea.Cmd {
	a := p.receipt
	if !p.manual && key == "q" {
		return m.readAgentSteers()
	}
	if !p.manual && (key == "tab" || key == "shift+tab") {
		step := 1
		if key == "shift+tab" {
			step = -1
		}
		m.cycleAgentReceipt(p, step)
		return nil
	}
	if !m.canCheckAgentWrite(a) {
		p.note = m.ui().text("请等待提交完成，并在有原授权的连接核实", "Wait for submission, then verify with the original permissions.")
		return nil
	}
	if !p.manual {
		switch key {
		case "h":
			return m.checkAgentExecution(a)
		case "r", "ctrl+r":
			if a.receipt.NeedsMedia() {
				return m.checkChatMediaReceipt(p, a, false)
			}
			return p.read(m, "receipt", func(ctx context.Context) agentControlMsg {
				v, err := p.client.CheckAgentControl(ctx, a.receipt)
				return agentControlMsg{result: v, err: err}
			})
		case "v", "n":
			if key == "n" && a.method() != "start_turn" && a.method() != localipc.SteerTurn {
				return nil
			}
			p.manual, p.restore, p.armed, p.scroll = true, key == "n", false, 0
		}
		return nil
	}
	switch key {
	case "right":
		p.armed = true
	case "left":
		p.armed = false
	case "enter":
		if p.armed {
			if a.receipt.NeedsMedia() {
				return m.checkChatMediaReceipt(p, a, true)
			}
			m.finishAgentManual(p, a)
		}
	}
	return nil
}

func (m *coreModel) finishAgentManual(p *agentControlPanel, a *agentWrite) {
	if a.method() == "cancel_run" && a.tree == m.root.TreeID && a.run == m.root.RunID {
		m.cancelSent = false
	}
	if a.method() == "start_turn" {
		m.settleAgentDraft(a, p.restore)
	}
	if !p.restore && a.method() == localipc.SteerTurn {
		delete(m.agentControl.drafts, a.agentScope)
	}
	if !p.restore {
		m.consumeChatMedia(a)
	}
	m.removeAgentWrite(a)
	p.showReceipt(nil)
	p.note = m.ui().text("仅按人工核实解锁这一笔，未重发，未改投", "Manually verified. Unlocked only this request without resending or redirecting.")
	if a.step != nil && a.step.file != nil {
		a.step.file.invalid = true
		p.note = m.ui().text("仅解锁该笔，未发轮。原片段无法安全续传，请移除该附件后重选", "Only this request unlocked. No turn started. Cannot safely resume these chunks. Remove and reselect the file.")
	}
	m.selectionNotice(p.note)
}
