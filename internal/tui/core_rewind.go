package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreRewindPanel struct {
	ctx                    context.Context
	cancel                 context.CancelFunc
	params                 localipc.CheckpointParams
	turns                  []localipc.ConversationTurn
	more, loading, writing bool
	index, scroll          int
	plan                   localipc.CheckpointReply
}

type coreRewindReply struct {
	panel *coreRewindPanel
	page  localipc.RootTurnsPage
	plan  localipc.CheckpointReply
	err   error
}

func (m *coreModel) openRewind() tea.Cmd {
	if !m.turnsCapable || !m.client.Negotiated().Allows(localipc.RewindApply) {
		m.selectionNotice("当前 Core 不支持 /rewind")
		return nil
	}
	if m.root.TreeID == "" || m.busy() || m.phase != coreReady || m.work != nil || len(m.root.Pending) > 0 || m.root.ArchivedAt != "" {
		m.selectionNotice("请先打开空闲、未归档且没有待处理项的会话")
		return nil
	}
	m.setPanel(coreNoPanel)
	ctx, cancel := context.WithCancel(m.ctx)
	m.rewind = &coreRewindPanel{ctx: ctx, cancel: cancel, params: localipc.CheckpointParams{Workspace: m.cfg.Workspace, TreeID: m.root.TreeID, HeadSeq: m.root.HeadSeq}}
	return m.readRewind()
}

func (m *coreModel) readRewind() tea.Cmd {
	p, c := m.rewind, m.client
	p.loading = true
	m.refresh(false)
	target := p.params
	query := localipc.RootTurnsParams{Workspace: target.Workspace, TreeID: target.TreeID, HeadSeq: target.HeadSeq, IncludeInput: turnInputAllowed(c.Negotiated())}
	if len(p.turns) > 0 {
		query.BeforeStartSeq = new(p.turns[len(p.turns)-1].StartSeq)
	}
	return func() tea.Msg {
		if target.RunID != "" {
			r, err := c.RewindPreview(p.ctx, target)
			return coreRewindReply{panel: p, plan: r.Checkpoint, err: err}
		}
		result, err := c.RootTurns(p.ctx, query)
		return coreRewindReply{panel: p, page: result.RootTurns, err: err}
	}
}

func (m *coreModel) receiveRewind(msg coreRewindReply) {
	p := m.rewind
	if p == nil || p != msg.panel {
		return
	}
	if msg.err != nil {
		m.closePanel()
		m.selectionNotice("无法预览回滚 · " + coreErrorCode(msg.err))
		return
	}
	p.loading = false
	if msg.plan.Token != "" {
		p.plan, p.scroll = msg.plan, 0
	} else {
		p.index = len(p.turns)
		for _, t := range slices.Backward(msg.page.Turns) {
			p.turns = append(p.turns, t)
		}
		p.more = msg.page.HasMore
		if len(p.turns) == 0 {
			m.closePanel()
			m.selectionNotice("当前会话没有可回滚的轮次")
			return
		}
	}
	m.refresh(false)
}

func (m *coreModel) rewindKey(key string) tea.Cmd {
	p := m.rewind
	if p.writing {
		return nil
	}
	if key == "esc" {
		m.closePanel()
		return nil
	}
	if p.loading {
		return nil
	}
	if p.plan.Token == "" {
		switch key {
		case "down":
			if p.index+1 == len(p.turns) && p.more {
				return m.readRewind()
			}
			p.index = min(len(p.turns)-1, p.index+1)
		case "up":
			p.index = max(0, p.index-1)
		case "enter":
			p.params.RunID = p.turns[p.index].RunID
			return m.readRewind()
		}
	} else {
		switch key {
		case "1", "2", "3":
			if key != "2" && p.plan.Status != "ready" {
				return nil
			}
			p.params.Scope = map[string]string{"1": "code", "2": "conversation", "3": "both"}[key]
		case "backspace":
			p.plan = localipc.CheckpointReply{}
			p.params.RunID, p.params.Scope, p.scroll = "", "", 0
		case "enter":
			if p.params.Scope == "" || m.work != nil || m.root.HeadSeq != p.params.HeadSeq || m.phase != coreReady {
				return nil
			}
			p.writing = true
			m.refresh(false)
			client, params := m.client, p.params
			params.Token = p.plan.Token
			return m.begin(&coreWork{kind: coreRewind, turn: m.turnView()}, func(ctx context.Context) coreWorkResult {
				result, next, err := client.RewindApply(ctx, params)
				return coreWorkResult{client: next, err: err, rewind: result.Checkpoint}
			})
		default:
			rows, actions := p.lines(m.width)
			m.scrollPanel(&p.scroll, key, rows, actions)
		}
	}
	m.refresh(false)
	return nil
}

func (p *coreRewindPanel) lines(width int) ([]string, []string) {
	if p.writing {
		return []string{"正在回滚…"}, nil
	}
	if p.loading {
		return []string{"正在读取回滚预览…"}, []string{"Esc 取消"}
	}
	turn := p.turns[p.index]
	title := fmt.Sprintf("回到此轮之前 · 轮次起始 #%d · %s · %s", turn.StartSeq, turn.StartedAt, taskStateName(turn.State))
	if p.plan.Token == "" {
		text := "轮次 ID " + turn.RunID
		if turn.Input != nil {
			text = cleanCoreText(answerLine.Replace(turnInputText(turn.Input)))
		}
		return append(coreWrappedLines(title, width), ansi.Truncate(text, width, "…")), []string{"↑ ↓ 选择轮次（从最近开始） · Enter 预览 · Esc 取消"}
	}
	rows := []string{title, fmt.Sprintf("所选轮次及以后共 %d 轮。原始审计记录保留。", p.plan.TurnCount)}
	if p.plan.NativeOnly {
		rows = append(rows, "非 Git 仅保护 Native Write/Edit，Shell 和外部驱动直接写盘不受保护。")
	}
	if p.plan.Status == "ready" {
		rows = append(rows, fmt.Sprintf("代码将还原 %d 个路径", p.plan.PathCount))
	} else if p.plan.Status == "conflict" {
		rows = append(rows, "代码冲突，仅可回退对话")
	} else {
		rows = append(rows, "检查点不可用，仅可回退对话")
	}
	for _, name := range p.plan.Paths {
		rows = append(rows, cleanCoreText(name))
	}
	if len(p.plan.Paths) < p.plan.PathCount {
		rows = append(rows, "… 只展示部分路径")
	}
	action := "1 代码 · 2 对话 · 3 代码与对话"
	if p.plan.Status != "ready" {
		action = "2 对话"
	}
	if p.params.Scope != "" {
		action = "Enter 确认回滚 · " + rewindScopeName(p.params.Scope)
	}
	return strings.Split(ansi.Hardwrap(strings.Join(rows, "\n"), width, true), "\n"), []string{action, "Backspace 重选轮次 · Esc 取消"}
}

func rewindScopeName(scope string) string {
	return map[string]string{"code": "代码", "conversation": "对话", "both": "代码与对话"}[scope]
}

func rewindOutcome(r coreWorkResult) string {
	if r.err != nil {
		return "回滚未确认，请核对当前状态，勿重复提交 · " + coreErrorCode(r.err)
	}
	switch r.rewind.Status {
	case "applied":
		return "已回滚" + rewindScopeName(r.rewind.Scope)
	case "code_applied_only":
		return "代码已还原，审计写入失败，对话未更改"
	case "code_partial":
		return fmt.Sprintf("仅还原 %d 个路径，对话未变更", r.rewind.Applied)
	default:
		return "代码已还原，审计记录与对话状态待核实，请勿重复提交"
	}
}
