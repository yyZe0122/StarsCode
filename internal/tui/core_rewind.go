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
	turn                   coreRunView
	instance               string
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
		m.selectionNotice(m.ui().text("当前 Core 不支持 /rewind", "/rewind is unavailable on this Core"))
		return nil
	}
	if reason := m.treeEditBlock(); reason != "" {
		m.selectionNotice(reason)
		return nil
	}
	if m.root.TreeID == "" || m.busy() || !m.readyToWrite() || len(m.root.Pending) > 0 || m.root.ArchivedAt != "" || m.client.Disconnected() {
		m.selectionNotice(m.ui().text("请先打开空闲、未归档且没有待处理项的会话", "Open an idle, unarchived session without pending requests first"))
		return nil
	}
	m.setPanel(coreNoPanel)
	ctx, cancel := context.WithCancel(m.ctx)
	m.rewind = &coreRewindPanel{ctx: ctx, cancel: cancel, turn: m.turnView(), instance: m.client.Negotiated().InstanceID,
		params: localipc.CheckpointParams{Workspace: m.cfg.Workspace, TreeID: m.root.TreeID, HeadSeq: m.root.HeadSeq}}
	return m.readRewind()
}

func (m *coreModel) checkRewindTarget(p *coreRewindPanel) bool {
	h := m.client.Negotiated()
	if p.turn == m.turnView() && p.instance == h.InstanceID && h.Allows(localipc.RewindApply) && !m.client.Disconnected() &&
		p.params.Workspace == m.cfg.Workspace && p.params.TreeID == m.draftKey && p.params.HeadSeq == m.root.HeadSeq {
		return true
	}
	m.closePanel()
	m.selectionNotice(m.ui().text("会话或连接已变化，请重新预览回滚", "Session or connection changed. Preview rewind again."))
	return false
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
	if p == nil || p != msg.panel || !p.loading || !m.checkRewindTarget(p) {
		return
	}
	if msg.err != nil {
		m.closePanel()
		m.selectionNotice(m.ui().text("无法预览回滚 · ", "Cannot preview rewind · ") + coreErrorCode(msg.err))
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
			m.selectionNotice(m.ui().text("当前会话没有可回滚的轮次", "No turns to rewind in this session"))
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
	if p.loading || !m.checkRewindTarget(p) {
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
			if p.params.Scope == "" || !m.readyToWrite() || m.busy() || len(m.root.Pending) != 0 {
				return nil
			}
			if reason := m.treeEditBlock(); reason != "" {
				m.closePanel()
				m.selectionNotice(reason)
				return nil
			}
			params := p.params
			params.Token = p.plan.Token
			return m.beginAgentWrite(&coreWork{kind: coreRewind, turn: p.turn}, params, &agentWrite{
				agentScope: m.agentScope(), run: params.RunID, head: params.HeadSeq,
				label: m.ui().text("回滚 · ", "Rewind · ") + m.ui().rewindScopeName(params.Scope),
			})
		default:
			rows, actions := p.lines(m.width, m.ui())
			m.scrollPanel(&p.scroll, key, rows, actions)
		}
	}
	m.refresh(false)
	return nil
}

func (p *coreRewindPanel) lines(width int, l uiLanguage) ([]string, []string) {
	if p.writing {
		return []string{l.text("正在回滚…", "Rewinding…")}, nil
	}
	if p.loading {
		return []string{l.text("正在读取回滚预览…", "Loading preview…")}, []string{l.text("Esc 取消", "Esc cancel")}
	}
	turn := p.turns[p.index]
	title := fmt.Sprintf(l.text("回到此轮之前 · 轮次起始 #%d · %s · %s", "Rewind to before turn #%d · %s · %s"), turn.StartSeq, turn.StartedAt, l.taskStateName(turn.State))
	if p.plan.Token == "" {
		text := l.text("轮次 ID ", "Turn ID ") + turn.RunID
		if turn.Input != nil {
			text = cleanCoreText(answerLine.Replace(l.turnInputText(turn.Input)))
		}
		return append(coreWrappedLines(title, width), ansi.Truncate(text, width, "…")), []string{l.text("↑ ↓ 选择轮次（从最近开始） · Enter 预览 · Esc 取消", "↑ ↓ select (newest first) · Enter preview · Esc cancel")}
	}
	rows := []string{title, fmt.Sprintf(l.text("所选轮次及以后共 %d 轮。原始审计记录保留。", "%d turns from the selected one onward. Original audit records stay intact."), p.plan.TurnCount)}
	if p.plan.NativeOnly {
		rows = append(rows, l.text("非 Git 仅保护 Native Write/Edit，Shell 和外部驱动直接写盘不受保护。", "Outside Git, only Native Write/Edit is protected. Shell and external driver writes are unprotected."))
	}
	if p.plan.Status == "ready" {
		rows = append(rows, fmt.Sprintf(l.text("代码将还原 %d 个路径", "Code rewind will restore %d paths"), p.plan.PathCount))
	} else if p.plan.Status == "conflict" {
		rows = append(rows, l.text("代码冲突，仅可回退对话", "Code conflict. Only conversation rewind is available."))
	} else {
		rows = append(rows, l.text("检查点不可用，仅可回退对话", "Checkpoint unavailable. Only conversation rewind is available."))
	}
	for _, name := range p.plan.Paths {
		rows = append(rows, cleanCoreText(name))
	}
	if len(p.plan.Paths) < p.plan.PathCount {
		rows = append(rows, l.text("… 只展示部分路径", "… Only some paths shown"))
	}
	action := l.text("1 代码 · 2 对话 · 3 代码与对话", "1 code · 2 conversation · 3 both")
	if p.plan.Status != "ready" {
		action = l.text("2 对话", "2 conversation")
	}
	if p.params.Scope != "" {
		action = l.text("Enter 确认回滚 · ", "Enter confirm rewind · ") + l.rewindScopeName(p.params.Scope)
	}
	return strings.Split(ansi.Hardwrap(strings.Join(rows, "\n"), width, true), "\n"), []string{action, l.text("Backspace 重选轮次 · Esc 取消", "Backspace choose again · Esc cancel")}
}

func rewindScopeName(scope string) string {
	return uiLanguage(false).rewindScopeName(scope)
}

func (l uiLanguage) rewindScopeName(scope string) string {
	return map[string]string{"code": l.text("代码", "code"), "conversation": l.text("对话", "conversation"), "both": l.text("代码与对话", "code and conversation")}[scope]
}

func rewindOutcome(r coreWorkResult) string {
	return uiLanguage(false).rewindOutcome(r)
}

func (l uiLanguage) rewindOutcome(r coreWorkResult) string {
	if r.rewind.Status == "code_applied_log_unknown" {
		return l.text("代码已还原，审计记录与对话状态待核实，请勿重复提交", "Code restored. Check audit and conversation state. Do not retry.")
	}
	if coreErrorCode(r.err) == localipc.CodeCancelled {
		return l.text("回滚未提交，请重新核对连接和目标", "Rewind not submitted. Check the connection and target.")
	}
	if r.err != nil {
		return l.text("回滚未确认，请核对当前状态，勿重复提交 · ", "Rewind unconfirmed. Check the current state and do not retry · ") + coreErrorCode(r.err)
	}
	switch r.rewind.Status {
	case "applied":
		return l.text("已回滚", "Rewound ") + l.rewindScopeName(r.rewind.Scope)
	case "code_applied_only":
		return l.text("代码已还原，审计写入失败，对话未更改", "Code restored. Audit write failed. Conversation unchanged.")
	case "code_partial":
		return fmt.Sprintf(l.text("仅还原 %d 个路径，对话未变更", "Restored only %d paths. Conversation unchanged."), r.rewind.Applied)
	default:
		return l.text("回滚结果待核实", "Rewind outcome unverified")
	}
}
