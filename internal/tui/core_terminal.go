package tui

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Only the panel and its reads belong to a visit. A worktree command stays
// locked independently of the current project, session and connection.
type coreTerminal struct {
	panel   *terminalPanel
	pending []*terminalWrite
	cleaned map[string]localipc.WorkspaceProject
}

type terminalPanel struct {
	lang          uiLanguage
	target        reviewTarget
	mode, note    string
	read          *terminalRead
	watching      *terminalWriteJob
	focus, scroll int
	detail, help  bool
	confirm       *terminalConfirm
	edit          string
	editor        coreAnswerEditor

	usage terminalUsage
	quota terminalQuota
	logs  terminalLogs
	trees terminalTrees
}

type terminalRead struct {
	label string
	stop  context.CancelFunc
}

type terminalMsg struct {
	read    *terminalRead
	problem string
	apply   func(*terminalPanel, *coreModel) tea.Cmd
}

type terminalConfirm struct {
	title, body string
	armed       bool
	accept      func(*terminalPanel, *coreModel) tea.Cmd
}

func (m *coreModel) terminalActive() bool { return m.terminal.panel != nil }

func (m *coreModel) closeTerminal() {
	if p := m.terminal.panel; p != nil {
		p.stopRead()
		m.terminal.panel = nil
	}
}

func (p *terminalPanel) stopRead() {
	if p.read != nil {
		p.read.stop()
		p.read = nil
	}
	p.logs.stopFollow()
}

func (p *terminalPanel) current(m *coreModel) bool {
	if p != m.terminal.panel || p.target != m.reviewTarget() || m.client.Disconnected() || m.root.TreeKind == localipc.TreeKindWorkflow {
		return false
	}
	ack := m.client.Negotiated()
	if !ack.Supports(localipc.GroupCore) {
		return false
	}
	switch p.mode {
	case "receipts":
		return m.cfg.Persistent && ack.Allows(localipc.GetCommandReceipt) && ack.Allows(localipc.RootWorktreeCreate) && ack.Allows(localipc.RootWorktreeClean)
	case "worktree", "branches":
		return m.cfg.Persistent && ack.Allows(localipc.ListWorkspaces) && ack.Allows(localipc.RootWorktreeBranches)
	case "quota":
		return m.cfg.Persistent && m.cfg.Redial != nil && ack.Allows(localipc.ConfigCatalog) && ack.Allows(localipc.ConfigGet) && ack.Allows(localipc.OfficialQuotaRead)
	case "logs":
		// diagnostics is granted on the dedicated connection, never on main.
		return m.cfg.Redial != nil
	case "models":
		return ack.Allows(localipc.ModelUsage)
	case "usage", "turns":
		return m.phase == coreReady && !m.treeSync.selection && m.draftKey == p.target.turn.TreeID &&
			p.usage.head <= m.root.HeadSeq && ack.Allows(localipc.TurnUsage) && (p.mode != "turns" || ack.Allows(localipc.RootTurns))
	}
	return false
}

// Leave an expired modal in place. A pending key or paste must not reach the
// ordinary composer after a stream, recipient or privilege change.
func (m *coreModel) syncTerminal() {
	p := m.terminal.panel
	if p != nil && p.mode != "expired" && !p.current(m) {
		p.stopRead()
		*p = terminalPanel{mode: "expired"}
	}
}

func (m *coreModel) openTerminal(key string) tea.Cmd {
	switch key {
	case "usage", "quota", "worktree", "logs":
	default:
		return nil
	}
	if m.root.TreeKind == localipc.TreeKindWorkflow {
		m.selectionNotice(m.ui().starsReadOnly())
		return nil
	}
	m.setPanel(coreNoPanel)
	p := &terminalPanel{lang: m.ui(), target: m.reviewTarget(), mode: key}
	m.terminal.panel = p
	if key == "worktree" && len(m.terminal.pending) > 0 {
		p.mode = "receipts"
	}
	if key == "usage" && (m.root.RunID == "" || !m.client.Negotiated().Allows(localipc.TurnUsage)) {
		p.mode = "models"
	}
	m.syncTerminal()
	return p.reload(m)
}

func (p *terminalPanel) reload(m *coreModel) tea.Cmd {
	p.stopRead()
	p.focus, p.scroll, p.detail, p.help, p.note = 0, 0, false, false, ""
	switch p.mode {
	case "usage", "turns", "models":
		return p.openUsage(m, p.mode)
	case "quota":
		return p.loadQuotas(m)
	case "logs":
		return p.loadLogs(m, p.logs.filter, nil)
	case "worktree", "branches":
		return p.loadTrees(m)
	}
	return nil
}

func (p *terminalPanel) start(m *coreModel, label string, read func(context.Context, *coreclient.Client) terminalMsg) tea.Cmd {
	p.stopRead()
	if !p.current(m) {
		m.syncTerminal()
		return nil
	}
	ctx, stop := context.WithTimeout(m.ctx, 45*time.Second)
	job := &terminalRead{label, stop}
	p.read, p.note, p.scroll = job, "", 0
	c, lang := p.target.client, p.lang
	return func() tea.Msg {
		defer stop()
		msg := read(ctx, c)
		if ctx.Err() != nil {
			msg = terminalMsg{problem: lang.text("读取超时或已取消，请重新核对", "Read timed out or was cancelled. Check again.")}
		}
		msg.read = job
		return msg
	}
}

func (m *coreModel) receiveTerminal(msg terminalMsg) tea.Cmd {
	m.syncTerminal()
	p := m.terminal.panel
	if p == nil || msg.read == nil || p.read != msg.read {
		return nil
	}
	p.read = nil
	if msg.problem != "" {
		p.note = msg.problem
		return nil
	}
	return msg.apply(p, m)
}

func (p *terminalPanel) review(title, body string, accept func(*terminalPanel, *coreModel) tea.Cmd) {
	p.note, p.scroll = "", 0
	p.confirm = &terminalConfirm{title: title, body: body, accept: accept}
}

func (p *terminalPanel) setEditor(e coreAnswerEditor) {
	if !utf8.ValidString(e.text) || len(e.text) > 1024 || starUnsafe(e.text, false) || starSensitive(e.text) {
		p.note = p.lang.text("只接受单行普通文本，不能含凭据或控制符", "One line only. No credentials or control characters.")
		return
	}
	p.editor, p.note = e, ""
}

func (m *coreModel) terminalPaste(s string) {
	m.syncTerminal()
	if p := m.terminal.panel; p != nil && p.edit != "" {
		e := p.editor
		e.insert(s)
		p.setEditor(e)
	}
}

func (m *coreModel) terminalKey(msg tea.KeyPressMsg) tea.Cmd {
	tr := m.ui().text
	m.syncTerminal()
	p := m.terminal.panel
	key := strings.ToLower(msg.String())
	if msg.IsRepeat && key != "up" && key != "down" && key != "pgup" && key != "pgdown" && key != "backspace" {
		return nil
	}
	if key == "esc" {
		switch {
		case p.help:
			p.help, p.scroll = false, 0
		case p.confirm != nil:
			p.confirm, p.scroll, p.note = nil, 0, ""
		case p.edit != "":
			p.edit, p.editor, p.note = "", coreAnswerEditor{}, ""
		case p.read != nil:
			p.stopRead()
			p.note = tr("已停止等待，按 R 重读", "Stopped waiting. Press R to reload.")
		case p.detail:
			p.detail, p.scroll = false, 0
		case p.mode == "branches":
			p.mode, p.focus, p.note = "worktree", p.trees.selection, ""
		case p.mode == "receipts" && p.current(m):
			return p.loadTrees(m)
		case p.mode == "usage" && p.usage.turnList != nil:
			return p.readUsage(m, "turns", *p.usage.turnList)
		default:
			m.closePanel()
		}
		return nil
	}
	if p.mode == "expired" {
		if key == "r" && m.client.Disconnected() && m.cfg.Persistent && m.cfg.Redial != nil && m.stream == nil && m.work == nil && m.resume == nil {
			m.closePanel()
			m.phase = coreReconnecting
			m.selectionNotice(tr("重新连接后请重新打开工具核对原请求", "After reconnecting, reopen the tool to verify the original request."))
			return m.advance()
		}
		return nil
	}
	if p.read != nil {
		return nil
	}
	if p.edit != "" {
		switch key {
		case "enter":
			if p.mode == "logs" {
				return p.editLogTree(m)
			}
			p.reviewCreate(m)
		case "ctrl+u":
			p.editor, p.note = coreAnswerEditor{}, ""
		default:
			e := p.editor
			e.key(msg)
			p.setEditor(e)
		}
		return nil
	}
	if key == "?" && p.confirm == nil {
		if p.watching != nil {
			p.watching, p.note = nil, ""
		}
		p.help, p.scroll = !p.help, 0
		return nil
	}
	if p.navigate(m, key) || p.help {
		return nil
	}
	if r := p.confirm; r != nil {
		switch key {
		case "right":
			r.armed = true
		case "left":
			r.armed = false
		case "enter":
			if r.armed {
				p.confirm, p.scroll = nil, 0
				return r.accept(p, m)
			}
		}
		return nil
	}
	if p.detail {
		return nil
	}
	if key == "r" && p.mode != "receipts" {
		return p.reload(m)
	}
	switch p.mode {
	case "usage", "turns", "models":
		return p.usageKey(m, key)
	case "quota":
		return p.quotaKey(m, key)
	case "logs":
		return p.logsKey(m, key)
	case "worktree", "branches", "receipts":
		return p.treeKey(m, key)
	}
	return nil
}
