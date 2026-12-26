package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreAgentControl struct {
	panel      *agentControlPanel
	epoch      uint64
	pending    []*agentWrite
	drafts     map[agentScope]*agentGuide
	lastCancel *agentWrite
}

type agentGuide struct {
	instance, run  string
	start, binding int64
	editor         coreAnswerEditor
}

type agentControlPanel struct {
	client                                   *coreclient.Client
	stream                                   *coreStream
	workspace                                string
	turn                                     coreRunView
	query                                    *agentControlQuery
	steers                                   localipc.TurnSteersResult
	selection                                localipc.HandoffSelection
	receipt, execution                       *agentWrite
	review                                   *agentReview
	editing, armed, checked, manual, restore bool
	focus, scroll                            int
	note, result                             string
}

type agentReview struct {
	write  *agentWrite
	params any
	scope  string
}

type agentControlQuery struct {
	kind string
	stop context.CancelFunc
}

type agentControlMsg struct {
	query       *agentControlQuery
	mediaGrant  *agentWrite
	mediaResult coreclient.ChatMediaResult
	steers      localipc.TurnSteersResult
	result      coreclient.AgentControlResult
	admission   int64
	status      string
	err         error
}

func (m *coreModel) agentControlActive() bool { return m.agentControl.panel != nil }

func (m *coreModel) closeAgentControl() {
	if p := m.agentControl.panel; p != nil && p.query != nil {
		p.query.stop()
	}
	m.agentControl.panel = nil
	m.agentControl.epoch++
}

func (p *agentControlPanel) current(m *coreModel) bool {
	return p == m.agentControl.panel && p.client == m.client && p.stream == m.stream && p.turn == m.turnView() &&
		p.workspace == m.cfg.Workspace && p.client.Negotiated().Supports(localipc.GroupCore)
}

func (m *coreModel) agentLive() bool {
	return m.root.TreeID == m.draftKey && !m.treeSync.needed && m.treeSync.query == nil && m.agentRunLive()
}

// Single answers have their own verified interaction and lineage. A pending
// task-tree refresh need not block them while the run and binding are current.
func (m *coreModel) agentRunLive() bool {
	s := m.stream
	if s == nil || s.gen != m.gen || s.ctx.Err() != nil || m.phase != coreReady || m.client.Disconnected() ||
		m.root.State != "running" || m.root.TreeKind == localipc.TreeKindWorkflow ||
		m.treeSync.selection || m.treeSync.ahead != nil || m.cancelSent {
		return false
	}
	select {
	case <-s.subscribed:
		return true
	default:
		return false
	}
}

func (m *coreModel) newAgentPanel() *agentControlPanel {
	m.closeAgentControl()
	p := &agentControlPanel{client: m.client, stream: m.stream, workspace: m.cfg.Workspace, turn: m.turnView()}
	m.agentControl.panel = p
	m.confirm = coreRunView{}
	return p
}

func (m *coreModel) openAgentControl() tea.Cmd {
	m.setPanel(coreNoPanel)
	p := m.newAgentPanel()
	if !m.client.Negotiated().Supports(localipc.GroupCore) {
		p.note = m.ui().unsupported()
		return nil
	}
	for _, w := range m.agentControl.pending {
		if w.agentScope == m.agentScope() {
			p.showReceipt(w)
			return nil
		}
	}
	return m.readAgentSteers()
}

func (p *agentControlPanel) read(m *coreModel, kind string, run func(context.Context) agentControlMsg) tea.Cmd {
	if p.query != nil || !p.current(m) || m.client.Disconnected() {
		p.note = m.ui().text("连接或目标已变化，请重新读取", "Connection or target changed. Reload.")
		return nil
	}
	ctx, stop := context.WithTimeout(m.ctx, 15*time.Second)
	q := &agentControlQuery{kind: kind, stop: stop}
	p.query, p.note, p.armed = q, "", false
	return func() tea.Msg {
		defer stop()
		msg := run(ctx)
		msg.query = q
		return msg
	}
}

func (m *coreModel) readAgentSteers() tea.Cmd {
	p := m.agentControl.panel
	p.review, p.receipt, p.execution = nil, nil, nil
	if a := m.agentControl.lastCancel; a != nil && a.agentScope == m.agentScope() && a.receipt.CanCheck(m.client) {
		p.execution = a
	}
	p.focus, p.scroll, p.result = 0, 0, ""
	p.steers, p.selection = localipc.TurnSteersResult{}, m.root.Selection
	if m.root.TreeKind == localipc.TreeKindWorkflow {
		p.note = m.ui().starsReadOnly()
		return nil
	}
	if m.root.TreeID == "" || m.root.RunID == "" || m.phase != coreReady {
		p.note = m.ui().text("请从项目会话列表打开普通会话。V 查看本项目回执", "Open a chat from project sessions. V project receipts.")
		if m.agentLostTarget() {
			p.note = m.ui().text("L 核对失租轮次 · V 查看本项目回执", "L review lost lease · V project receipts")
		}
		return nil
	}
	return p.querySteers(m, "queue")
}

func (p *agentControlPanel) querySteers(m *coreModel, kind string) tea.Cmd {
	c := p.client
	if !c.Negotiated().Allows(localipc.GetTurnSteers) {
		p.note = m.ui().unsupported()
		return nil
	}
	params := localipc.GetTurnSteersParams{Workspace: p.workspace, TreeID: p.turn.TreeID, RunID: p.turn.RunID}
	if kind == "withdraw" {
		params.SteerID = p.review.write.item
	}
	return p.read(m, kind, func(ctx context.Context) agentControlMsg {
		v, err := c.GetTurnSteers(ctx, params)
		return agentControlMsg{steers: v, err: err}
	})
}

func (m *coreModel) receiveAgentControl(msg agentControlMsg) tea.Cmd {
	p := m.agentControl.panel
	if p == nil || msg.query == nil || p.query != msg.query || !p.current(m) {
		return nil
	}
	p.query = nil
	if m.client.Disconnected() {
		p.note = m.ui().text("连接已断开，R 重连。待核实请求仍锁定", "Disconnected. R reconnect. Unverified requests remain locked.")
		return nil
	}
	if msg.query.kind == "receipt" || msg.query.kind == "manualMedia" {
		a := p.receipt
		if !m.canCheckAgentWrite(a) {
			return nil
		}
		if a.receipt.NeedsMedia() && msg.mediaGrant != a {
			p.note = m.ui().text("未取得原请求需要的媒体权限，仍锁定", "Original media permission unavailable. Still locked.")
			return nil
		}
		if msg.query.kind == "manualMedia" {
			if p.manual && msg.mediaGrant == a {
				m.finishAgentManual(p, a)
			}
			return nil
		}
		if code := coreErrorCode(msg.err); msg.err != nil && (code == "" || code == localipc.CodeRunUnresolved) {
			p.note = m.ui().text("未取得原请求的确定回执，仍锁定。请核实后再操作", "No conclusive receipt. Still locked. Verify the original request before proceeding.")
			if msg.result.Rewind.Status != "" {
				p.note = m.ui().rewindOutcome(coreWorkResult{rewind: msg.result.Rewind})
			}
			return nil
		}
		m.removeAgentWrite(a)
		if a.step != nil {
			m.settleChatMediaStep(p, a, msg.mediaResult, msg.err)
			return nil
		}
		m.settleAgentControl(p, a, coreWorkResult{started: msg.result.Started, rewind: msg.result.Rewind, err: msg.err})
		return nil
	}
	if msg.err != nil {
		p.review = nil
		p.note = m.ui().text("无法核实原目标，请重新读取", "Could not verify original target. Reload.")
		if code := coreErrorCode(msg.err); code != "" {
			p.note += " · " + code
		}
		return nil
	}
	switch msg.query.kind {
	case "queue":
		v := msg.steers
		if m.phase != coreReady || v.RunID != p.turn.RunID || m.root.StartSeq != 0 && v.StartSeq != m.root.StartSeq ||
			p.selection != m.root.Selection || m.root.TreeKind == localipc.TreeKindWorkflow {
			p.note = m.ui().text("轮次或绑定已变，R 重新读取", "Turn or binding changed. R reload.")
			return nil
		}
		p.steers = v
	case "steer", "withdraw":
		r, v := p.review, msg.steers
		valid := v.RunID == p.turn.RunID && v.StartSeq == p.steers.StartSeq && v.HeadSeq >= p.steers.HeadSeq &&
			m.readyToWrite() && !m.sessionReadOnly() && m.draftKey == p.turn.TreeID
		if msg.query.kind == "steer" {
			valid = valid && p.canGuide(m) && p.guideMatches(m) && v.Mode == p.steers.Mode &&
				v.BindingSeq == p.steers.BindingSeq && !agentQueueFull(v)
		} else {
			item := p.steers.Items[p.focus]
			valid = valid && len(v.Items) == 1 && v.Items[0].SteerID == r.write.item && v.Items[0].State == item.State &&
				v.Items[0].UpdatedSeq == item.UpdatedSeq && agentWithdrawable(item) &&
				(r.write.text == "" || agentHeldText(v.Items[0]) == r.write.text)
		}
		if !valid {
			p.review, p.note = nil, m.ui().text("队列或目标已变，未提交。R 重新读取", "Queue or target changed. Nothing submitted. R reload.")
			return nil
		}
		return p.send(m, r)
	case "resolve":
		a := p.review.write
		if !m.agentLostTarget() || msg.steers.HeadSeq != a.head || msg.steers.Mode != "disabled" || msg.steers.RunID == "" {
			p.review, p.note = nil, m.ui().text("会话已变化，请刷新后重新核实", "Session changed. Refresh and verify again.")
			return nil
		}
		a.run = msg.steers.RunID
	case "cancel":
		p.finishTaskLookup(m, msg)
	case "history":
		p.result = msg.status
		p.note = m.ui().text("执行记录仅供核对，不能替代原请求回执", "Execution history does not establish the original request outcome.")
	}
	return nil
}

func (p *agentControlPanel) send(m *coreModel, r *agentReview) tea.Cmd {
	return m.beginAgentWrite(&coreWork{kind: coreAgentAction, turn: p.turn, agentPanel: p}, r.params, r.write)
}

func agentQueueFull(v localipc.TurnSteersResult) bool {
	return len(v.Items) >= localipc.MaxSteers && !slices.ContainsFunc(v.Items, func(i localipc.SteerItem) bool {
		return i.State != "queued" && i.State != "deferred" && i.State != "sending"
	})
}

func (p *agentControlPanel) canGuide(m *coreModel) bool {
	v := p.steers
	return p.current(m) && m.agentLive() && !m.sessionReadOnly() && !m.agentStartBlocked() &&
		m.client.Negotiated().Allows(localipc.SteerTurn) && !m.inCancelledScope(p.turn.TreeID) &&
		v.RunID == p.turn.RunID && v.StartSeq == m.root.StartSeq && v.BindingSeq <= m.root.HeadSeq &&
		p.selection == m.root.Selection && (v.Mode == "live" || v.Mode == "queue")
}

func (p *agentControlPanel) guideMatches(m *coreModel) bool {
	g := m.agentControl.drafts[m.agentScope()]
	return g != nil && g.instance == p.client.Negotiated().InstanceID && g.run == p.turn.RunID &&
		g.start == p.steers.StartSeq && g.binding == p.steers.BindingSeq
}

func (m *coreModel) editAgentGuide(move bool) {
	p, key := m.agentControl.panel, m.agentScope()
	if !p.canGuide(m) {
		p.note = m.ui().text("当前不可引导。R 重新读取或保留普通草稿", "Guidance unavailable. R reload or keep the draft.")
		return
	}
	if m.agentControl.drafts == nil {
		m.agentControl.drafts = make(map[agentScope]*agentGuide)
	}
	g := m.agentControl.drafts[key]
	if g != nil && !p.guideMatches(m) && g.editor.text != "" {
		p.note = m.ui().text("原引导的目标已变，先按 D 转回普通草稿", "Guidance target changed. D to move it back to the draft first.")
		return
	}
	if g == nil || g.editor.text == "" {
		g = &agentGuide{instance: m.client.Negotiated().InstanceID, run: p.turn.RunID, start: p.steers.StartSeq, binding: p.steers.BindingSeq}
		m.agentControl.drafts[key] = g
	}
	if move {
		if g.editor.text != "" || m.input.Value() == "" {
			p.note = m.ui().text("须有普通草稿且引导为空。E 可单独编辑引导", "Requires a draft and empty guidance. E to edit guidance separately.")
			return
		}
		g.editor.insert(m.input.Value())
		m.input.Reset()
	}
	p.editing, p.note, p.scroll = true, "", 0
}

func (m *coreModel) reviewAgentGuide() {
	p := m.agentControl.panel
	if !p.canGuide(m) || !p.guideMatches(m) {
		p.editing, p.note = false, m.ui().text("目标已变，D 转回普通草稿或 R 重新读取", "Target changed. D move back to draft or R reload.")
		return
	}
	text := m.agentControl.drafts[m.agentScope()].editor.text
	if !utf8.ValidString(text) || len(text) > localipc.HistoryInputInlineBytes || strings.TrimSpace(text) == "" {
		p.note = m.ui().text("引导须为非空 UTF-8 文本，最多 8192 字节", "Guidance must be nonempty UTF-8 text, up to 8192 bytes.")
		return
	}
	if agentQueueFull(p.steers) {
		p.note = m.ui().text("已有 16 条待处理引导，请稍后刷新", "16 guidance items pending. Refresh later.")
		return
	}
	v := p.steers
	label := m.ui().text("引导本轮，未及时送达时排队续轮", "Guide this turn or queue for a follow-up if too late")
	if v.Mode == "queue" {
		label = m.ui().text("排队续轮", "Queue for follow-up")
	}
	p.review = &agentReview{write: &agentWrite{agentScope: m.agentScope(), run: v.RunID, label: label, head: v.BindingSeq},
		params: localipc.SteerTurnParams{Workspace: p.workspace, TreeID: p.turn.TreeID, RunID: v.RunID, StartSeq: v.StartSeq, BindingSeq: v.BindingSeq, Input: text},
		scope:  fmt.Sprintf(m.ui().text("仅发送以下文字给当前模型 %s · 轮次起始 #%d · 绑定 #%d。斜杠命令按原文传递。正常结束后队列可自动续轮，可能额外计费。已投递不可撤回。", "Send only the text below to the current model %s · turn start #%d · binding #%d. Slash commands are literal. On normal completion, queued guidance can start a follow-up and incur extra charges. Delivered guidance cannot be withdrawn."), p.selection.Model, v.StartSeq, v.BindingSeq)}
	p.editing, p.armed, p.note, p.scroll = false, false, "", 0
}

func agentWithdrawable(i localipc.SteerItem) bool {
	return i.State == "queued" || i.State == "deferred" || i.State == "held"
}

func agentHeldText(i localipc.SteerItem) string {
	in := i.Input
	if i.State == "held" && in != nil && in.Kind == "user" && in.State == "recorded" && in.Bytes > 0 &&
		in.Bytes <= localipc.HistoryInputInlineBytes && in.Bytes == len(in.Text) && utf8.ValidString(in.Text) {
		return in.Text
	}
	return ""
}

func (m *coreModel) reviewAgentWithdraw(take bool) {
	p := m.agentControl.panel
	if len(p.steers.Items) == 0 || !m.readyToWrite() || m.sessionReadOnly() || !p.client.Negotiated().Allows(localipc.WithdrawSteer) {
		p.note = m.ui().text("请先读取可操作的队列", "Load an available queue first.")
		return
	}
	i := p.steers.Items[p.focus]
	if !agentWithdrawable(i) {
		p.note = m.ui().text("仅等待投递、排队或暂停项可撤回", "Only waiting, queued or paused items can be withdrawn.")
		return
	}
	a := &agentWrite{agentScope: m.agentScope(), run: p.turn.RunID, item: i.SteerID, label: m.ui().text("撤回引导", "Withdraw guidance"), head: i.UpdatedSeq}
	scope := m.ui().text("该项将从待投递队列撤回，不会发送或自动恢复到草稿。", "Remove this item from the queue without sending or restoring it to the draft.")
	if take {
		a.text = agentHeldText(i)
		if a.text == "" {
			p.note = m.ui().text("仅可取回已暂停且有完整可读正文的引导", "Only paused guidance with complete, readable text can be retrieved.")
			return
		}
		a.label, scope = m.ui().text("取回暂停项", "Retrieve paused guidance"), m.ui().text("先撤回该项，确认成功后追加到原会话的普通草稿，保留已有文字，不会自动发送。", "Withdraw this item. Once confirmed, append it to the original chat draft without replacing existing text or sending it.")
	}
	p.review = &agentReview{write: a, scope: scope,
		params: localipc.WithdrawSteerParams{Workspace: p.workspace, TreeID: a.tree, RunID: a.run, SteerID: a.item}}
	p.armed, p.note, p.scroll = false, "", 0
}
