package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreSharedPanel struct {
	turn          coreRunView
	instance      string
	params        localipc.ReadSharedContextParams
	previous      []string
	page          localipc.SharedContextPage
	index, scroll int
	stop          context.CancelFunc
	request       uint64
	notice, edit  string
	editor        *coreAnswerEditor
	choices       localipc.HandoffContext
	changed       bool
}

type coreSharedReply struct {
	panel   *coreSharedPanel
	request uint64
	page    localipc.SharedContextPage
	err     error
}

func (m *coreModel) stopShared() {
	if p := m.shared; p != nil {
		if p.stop != nil {
			p.stop()
		}
		m.shared = nil
	}
}

func (m *coreModel) openShared() tea.Cmd {
	if m.shared != nil {
		m.stopShared()
		m.refresh(false)
		return nil
	}
	ack := m.client.Negotiated()
	if !ack.Supports(localipc.GroupCore) {
		m.selectionNotice("unsupported_command · Core 未启用共享资料")
		return nil
	}
	if !m.readyToWrite() || m.root.TreeID == "" || m.root.HeadSeq == 0 {
		m.selectionNotice("请先打开会话，等待读取完成")
		return nil
	}
	p := &coreSharedPanel{turn: m.turnView(), instance: ack.InstanceID,
		params: localipc.ReadSharedContextParams{Workspace: m.cfg.Workspace, TreeID: m.root.TreeID, HeadSeq: m.root.HeadSeq}}
	if h := m.handoff; h != nil {
		h.confirm = false
		if !m.handoffReady(h) || h.prepared.Plan == nil {
			m.selectionNotice("当前预览无法选择共享资料")
			return nil
		}
		v := h.prepared
		p.params.Target = &localipc.SharedContextTarget{
			Driver: v.Target.Driver, Model: v.Target.Model, Action: v.Plan.Action, Mode: v.Target.RequestedMode,
		}
		p.choices = contextWithSkips(*h.params.Context, v.Plan)
	} else {
		m.setPanel(coreNoPanel)
	}
	m.shared, m.notice = p, ""
	return m.queryShared(p)
}

func (m *coreModel) queryShared(p *coreSharedPanel) tea.Cmd {
	ctx, stop := context.WithCancel(m.ctx)
	p.stop, p.notice, p.scroll, p.index = stop, "", 0, 0
	p.page = localipc.SharedContextPage{}
	p.request++
	request, c, params := p.request, m.client, p.params
	m.refresh(false)
	return func() tea.Msg {
		defer stop()
		v, err := c.ReadSharedContext(ctx, params)
		return coreSharedReply{p, request, v.SharedContext, err}
	}
}

func (m *coreModel) currentShared(p *coreSharedPanel) bool {
	ack := m.client.Negotiated()
	return p == m.shared && p.turn == m.turnView() && p.instance == ack.InstanceID && ack.Supports(localipc.GroupCore) &&
		p.params.HeadSeq == m.root.HeadSeq && (p.params.Target == nil || m.handoff != nil && m.handoffReady(m.handoff))
}

func (m *coreModel) applyShared(msg coreSharedReply) {
	p := msg.panel
	if !m.currentShared(p) || p.request != msg.request || p.stop == nil {
		return
	}
	p.stop()
	p.stop = nil
	if msg.err != nil {
		p.notice = coreTurnError(msg.err, p.params.Target != nil)
	} else if msg.page.HeadSeq == p.params.HeadSeq {
		p.page = msg.page
	}
	m.refresh(false)
}

func (m *coreModel) sharedKey(p *coreSharedPanel, msg tea.KeyPressMsg) tea.Cmd {
	if p.stop != nil || !m.currentShared(p) {
		return nil
	}
	key := msg.String()
	if p.edit != "" {
		if key == "enter" {
			return m.commitSharedEdit(p)
		}
		if p.editor != nil {
			switch {
			case key == "ctrl+u":
				*p.editor = coreAnswerEditor{}
			case p.edit == "run" && (key == "up" || key == "down"):
				id := m.chooseSharedRun(p.editor.text, key == "up")
				*p.editor = coreAnswerEditor{text: id, cursor: len(id)}
			default:
				p.editor.key(msg)
			}
			p.notice = ""
			m.refresh(false)
		}
		return nil
	}
	switch key {
	case "r", "f", "k":
		value := p.params.Keyword
		p.edit = "keyword"
		if key == "r" {
			p.edit, value = "run", p.params.RunID
			if value == "" {
				value = p.turn.RunID
			}
		} else if key == "f" {
			p.edit, value = "path", p.params.Path
		}
		p.editor = &coreAnswerEditor{text: value, cursor: len(value)}
		p.scroll, p.notice = 0, ""
	case "right":
		if p.page.NextCursor != "" {
			p.previous = append(p.previous, p.params.Cursor)
			p.params.Cursor = p.page.NextCursor
			return m.queryShared(p)
		}
	case "left":
		if n := len(p.previous); n > 0 {
			p.params.Cursor, p.previous = p.previous[n-1], p.previous[:n-1]
			return m.queryShared(p)
		}
	case "enter":
		if p.params.Target != nil {
			m.stopShared()
			if p.changed {
				h := m.handoff
				h.params.Context = &p.choices
				return m.prepareHandoff(h, nil)
			}
		} else {
			return m.queryShared(p)
		}
	case "pgup", "pgdown", "home", "end":
		m.scrollPanel(&p.scroll, key, m.sharedRows(p), m.sharedActions(p))
		return nil
	default:
		if len(p.page.Items) == 0 {
			return nil
		}
		item := p.page.Items[p.index]
		p.scroll, p.notice = 0, ""
		switch key {
		case "up":
			p.index = max(0, p.index-1)
		case "down":
			p.index = min(len(p.page.Items)-1, p.index+1)
		case "i", "x", "d":
			if p.params.Target != nil {
				if key == "d" && slices.Contains(m.handoff.prepared.Plan.Skipped, item.Ref) {
					key = "x" // A hand-edited omission can only be brought back by explicit inclusion.
				}
				p.pick(item.Ref, key)
			}
		case "p", "c", "e", "w", "b", "s":
			if !m.readyToWrite() || m.busy() {
				p.notice = "请等本轮结束再修改共享资料"
				break
			}
			switch key {
			case "p":
				p.edit = "pin"
				if item.Pinned {
					p.edit = "unpin"
				}
			case "c":
				p.edit = "confirm"
			case "e":
				p.edit = "correct"
				p.editor = &coreAnswerEditor{}
			case "w":
				p.edit = "withdraw"
			case "b":
				p.edit = "exclude"
			case "s":
				p.edit = "restore"
			}
		}
	}
	m.refresh(false)
	return nil
}

func (m *coreModel) chooseSharedRun(current string, up bool) string {
	ids := []string{m.root.RunID}
	for _, page := range m.history.pages {
		for _, r := range page.Records {
			if r.RunID != "" && !slices.Contains(ids, r.RunID) {
				ids = append(ids, r.RunID)
			}
		}
	}
	at := slices.Index(ids, current)
	if up {
		return ids[(at+len(ids)-1)%len(ids)]
	}
	return ids[(at+1)%len(ids)]
}

func (p *coreSharedPanel) pick(ref, key string) {
	ctx := &p.choices
	if key != "d" && len(ctx.Include)+len(ctx.Exclude) >= localipc.MaxSharedContextRefs &&
		!slices.Contains(ctx.Include, ref) && !slices.Contains(ctx.Exclude, ref) {
		p.notice = fmt.Sprintf("最多选排 %d 片，请先取消其他点选", localipc.MaxSharedContextRefs)
		return
	}
	ctx.Include, ctx.Exclude = removeSharedRef(ctx.Include, ref), removeSharedRef(ctx.Exclude, ref)
	switch key {
	case "i":
		ctx.Include = append(ctx.Include, ref)
	case "x":
		ctx.Exclude = append(ctx.Exclude, ref)
	}
	p.changed = true
}

func (m *coreModel) commitSharedEdit(p *coreSharedPanel) tea.Cmd {
	var text string
	if p.editor != nil {
		text = p.editor.text
	}
	switch p.edit {
	case "run", "path", "keyword":
		switch p.edit {
		case "run":
			if text != "" && !coreID.MatchString(text) {
				p.notice = "请输入 32 位小写十六进制轮次 ID，或清空"
				m.refresh(false)
				return nil
			}
			p.params.RunID = text
		case "path":
			path := strings.ReplaceAll(text, "\\", "/")
			if path != "" && !localipc.ValidDiffPath(path) {
				p.notice = "请输入工作区相对路径，不能含 .. 或绝对路径"
				m.refresh(false)
				return nil
			}
			p.params.Path = path
		case "keyword":
			p.params.Keyword = text
		}
		p.editor, p.edit, p.params.Cursor, p.previous = nil, "", "", nil
		return m.queryShared(p)
	case "correct":
		if strings.TrimSpace(text) == "" || len(text) > 4096 || !utf8.ValidString(text) {
			p.notice = "更正需非空 UTF-8 正文，最多 4096 字节"
			m.refresh(false)
			return nil
		}
	}
	if !m.readyToWrite() || m.busy() {
		return nil
	}
	req := localipc.UpdateSharedContextParams{Workspace: p.params.Workspace, TreeID: p.params.TreeID, BaseHeadSeq: p.params.HeadSeq,
		Ref: p.page.Items[p.index].Ref, Op: p.edit, Text: text}
	c := m.client
	m.setPanel(coreNoPanel)
	m.notice = "正在更新共享资料"
	cmd := m.begin(&coreWork{kind: coreUpdateShared, turn: p.turn}, func(ctx context.Context) coreWorkResult {
		next, err := c.UpdateSharedContext(ctx, req)
		return coreWorkResult{client: next, err: err}
	})
	m.refresh(false)
	return cmd
}
