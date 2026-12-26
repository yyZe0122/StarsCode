package tui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const coreHandoffStale = "交接确认已失效，请重新准备"

type coreHandoffPanel struct {
	client      *coreclient.Client
	turn        coreRunView
	instance    string
	input       string
	selection   coreTurnSelection
	params      localipc.PrepareHandoffParams
	head        int64
	request     uint64
	edited      bool
	stop        context.CancelFunc
	prepared    *localipc.PrepareHandoffResult
	rows        []string
	rowsWidth   int
	rowsReady   bool
	editor      *coreAnswerEditor
	scroll      int
	confirm     bool
	replaceOnly bool
	unsent      bool
	stale       bool
	notice      string
}

type coreHandoffPrepared struct {
	panel   *coreHandoffPanel
	request uint64
	result  localipc.PrepareHandoffResult
	err     error
}

func (p *coreHandoffPanel) stopPrepare() {
	if p.stop != nil {
		p.stop()
		p.stop = nil
	}
}

func (m *coreModel) handoffBoundary() bool {
	return m.root.TreeKind != localipc.TreeKindWorkflow && m.root.TreeID != "" && m.root.TreeID == m.target.TreeID &&
		!m.sessionReadOnly() && !m.client.Disconnected() &&
		m.root.RunID == m.binding.runID && driver.TaskTerminal(m.root.State).Valid() &&
		m.binding.selection.BackendRef != "" && !m.busy()
}

func (m *coreModel) openHandoff(input string, selection coreTurnSelection) tea.Cmd {
	return m.prepareSwitch(input, selection, nil)
}

func (m *coreModel) canCheckResume(selection coreTurnSelection) bool {
	s := m.binding.selection
	return m.cfg.Persistent && m.client.HandoffNegotiated() && m.handoffBoundary() &&
		m.root.ArchivedAt == "" && (m.root.EffortLocked == nil || !*m.root.EffortLocked) &&
		(selection.model == nil || selection.model.ref == s.Model && selection.model.targetDriver(s.Driver) == s.Driver)
}

func (m *coreModel) previewReplacement(input string, selection coreTurnSelection, unsent bool) tea.Cmd {
	cmd := m.openHandoff(input, selection)
	if cmd != nil {
		m.handoff.replaceOnly, m.handoff.unsent = true, unsent
	}
	return cmd
}

func (m *coreModel) prepareSwitch(input string, selection coreTurnSelection, choices *localipc.HandoffContext) tea.Cmd {
	if m.chatMediaDraft() != nil {
		m.selectionNotice(m.ui().mediaTextOnly())
		return nil
	}
	ack := m.client.Negotiated()
	if problem := m.modelSelectionProblem(selection); problem != "" {
		m.selectionNotice(problem)
		return nil
	}
	switch {
	case selection.profile != nil || selection.role != nil && *selection.role != m.binding.selection.Role:
		m.selectionNotice(m.ui().text("交接不能更换恒星或职责，草稿已保留", "Handoff cannot change Star or role. Draft kept."))
	case m.pendingHandoffs[m.draftKey] != nil:
		m.selectionNotice(m.ui().handoffCheckNotice())
	case !ack.Supports(localipc.GroupCore):
		m.selectionNotice(m.ui().text("unsupported_command · Core 未协商 core", "unsupported_command · Core capability unavailable"))
	case m.busy():
		m.selectionNotice(m.ui().text("run_busy · 当前轮次仍在运行", "run_busy · Turn still running"))
	case !m.handoffBoundary():
		m.selectionNotice(m.ui().text("invalid_handoff · 请在最新轮次结束后准备交接", "invalid_handoff · Wait for the latest turn to finish."))
	case len(input) > driver.MaxHandoffInputBytes || !utf8.ValidString(input):
		m.selectionNotice(fmt.Sprintf(m.ui().text("invalid_input · 新问题须为 UTF-8，最多 %d 字节", "invalid_input · New question must be UTF-8, up to %d bytes"), driver.MaxHandoffInputBytes))
	case choices != nil && !ack.Supports(localipc.GroupCore):
		m.selectionNotice(m.ui().text("unsupported_command · 不支持共享资料，无法新开线程", "unsupported_command · Cannot create a new thread without shared context"))
	default:
		turn := m.modelTurnParams(input, selection)
		params := localipc.PrepareHandoffParams{
			Workspace: turn.Workspace, TreeID: m.root.TreeID,
			Mode: turn.Mode, Effort: turn.Effort, SystemPrompt: turn.SystemPrompt, SubagentModel: turn.SubagentModel,
			PromptLanguage: turn.PromptLanguage, SkipHistoryMedia: turn.SkipHistoryMedia, PermissionTier: turn.PermissionTier,
			Driver: m.binding.selection.Driver, Model: m.binding.selection.Model,
		}
		if target := selection.model; target != nil {
			params.Driver, params.Model = target.targetDriver(params.Driver), target.ref
		}
		if ack.Supports(localipc.GroupCore) {
			params.Context = &localipc.HandoffContext{InputBytes: len(input), InputSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(input)))}
			if choices != nil {
				params.Context.Fresh = choices.Fresh
				params.Context.Include, params.Context.Exclude = choices.Include, choices.Exclude
			}
		}
		m.setPanel(coreNoPanel)
		p := &coreHandoffPanel{client: m.client, turn: m.turnView(), instance: ack.InstanceID, input: input, selection: selection, params: params, head: m.root.HeadSeq}
		m.handoff = p
		m.notice = ""
		return m.prepareHandoff(p, nil)
	}
	return nil
}

func (m *coreModel) prepareHandoff(p *coreHandoffPanel, body *string) tea.Cmd {
	p.stopPrepare()
	p.request++
	request := p.request
	p.edited = body != nil
	p.rows = nil
	p.prepared, p.confirm, p.scroll, p.notice = nil, false, 0, ""
	ctx, stop := context.WithCancel(m.ctx)
	p.stop = stop
	c, params := m.client, p.params
	params.Body = body
	m.refresh(false)
	return func() tea.Msg {
		defer stop()
		result, err := c.PrepareHandoff(ctx, params)
		return coreHandoffPrepared{p, request, result, err}
	}
}

func (m *coreModel) applyHandoffPrepared(msg coreHandoffPrepared) {
	p := msg.panel
	if p != m.handoff || p.stop == nil || msg.request != p.request {
		return
	}
	p.stopPrepare()
	m.motion.openPanel()
	result := msg.result
	switch {
	case msg.err != nil:
		p.notice = m.ui().coreTurnError(msg.err, true)
	case p.replaceOnly && (result.Plan == nil || result.Plan.Action != "replace" || result.Plan.Reason != localipc.CodeResumeUnavailable ||
		result.Continuity == nil || result.Continuity.Resume.State != "blocked" || result.Target.BackendRef != ""):
		m.invalidateHandoff(m.ui().text("invalid_handoff · 未能核实原会话的恢复限制", "invalid_handoff · Could not verify resume restrictions"))
	default:
		body, err := driver.NewHandoff(result.Body)
		if err != nil || result.Bytes != len(result.Body) || result.SHA256 != body.SHA256() || !driver.ValidProfileRevision(result.ConfirmationSHA256) ||
			result.Source.Seq < 1 || result.Source.Seq > result.BaseSeq ||
			result.Target.Driver != p.params.Driver || result.Target.Model != p.params.Model ||
			(p.params.Mode != nil && result.Target.RequestedMode != *p.params.Mode) {
			m.invalidateHandoff(m.ui().text("invalid_handoff · Core 返回的交接预览与请求不符", "invalid_handoff · Core preview does not match request"))
		} else if p.params.Context != nil && result.BaseSeq != p.head {
			m.invalidateHandoff("")
		} else {
			p.prepared, p.editor = &result, nil
		}
	}
	m.reconcileHandoff()
	m.refresh(false)
}

func (m *coreModel) invalidateHandoff(reason string) {
	if p := m.handoff; p != nil && !p.stale {
		m.stopShared()
		p.stopPrepare()
		p.rows = nil
		p.prepared, p.editor, p.confirm, p.stale, p.scroll = nil, nil, false, true, 0
		p.notice = m.ui().handoffStale()
		if reason != "" {
			p.notice = reason + " · " + p.notice
		}
	}
}

func (m *coreModel) reconcileHandoff() {
	if p := m.handoff; p != nil && !p.stale {
		switch {
		case m.binding.running:
			m.invalidateHandoff(m.ui().text("run_busy · 当前轮次已开始", "run_busy · Turn already started"))
		case p.client != m.client || p.params.Workspace != m.cfg.Workspace || m.modelSelectionProblem(p.selection) != "" ||
			p.turn != m.turnView() || p.instance != m.client.Negotiated().InstanceID ||
			p.params.Context != nil && (m.root.HeadSeq != p.head || !m.client.Negotiated().Supports(localipc.GroupCore)) ||
			p.selection != m.selections[m.draftKey] || p.input != m.input.Value() || !m.handoffBoundary():
			m.invalidateHandoff("")
		case p.prepared != nil:
			result := p.prepared
			if m.root.HeadSeq > result.BaseSeq ||
				(m.root.HeadSeq == result.BaseSeq && m.binding.selection != result.Source.Selection) {
				m.invalidateHandoff("")
			}
		}
	}
}

func (m *coreModel) handoffReady(p *coreHandoffPanel) bool {
	// The existing subscription applies the missing prefix when preparation is ahead.
	return p == m.handoff && !p.stale && p.prepared != nil && m.root.HeadSeq == p.prepared.BaseSeq && m.readyToWrite()
}

func (m *coreModel) handoffKey(p *coreHandoffPanel, msg tea.KeyPressMsg) tea.Cmd {
	pressed := msg.String()
	if msg.IsRepeat && (pressed == "enter" || pressed == "right" || pressed == "tab") {
		return nil
	}
	if pressed == "tab" && p.editor == nil && !p.stale {
		m.toggleMode()
		return nil
	}
	if p.stop != nil || p.stale {
		return nil
	}
	if p.editor != nil {
		switch pressed {
		case "enter":
			body := p.editor.text
			if _, err := driver.NewHandoff(body); err == nil {
				return m.prepareHandoff(p, &body)
			}
			p.notice = fmt.Sprintf(m.ui().text("invalid_handoff · 正文须为非空白 UTF-8，最多 %d 字节", "invalid_handoff · Use nonblank UTF-8 text up to %d bytes"), driver.MaxHandoffBytes)
		case "ctrl+u":
			*p.editor = coreAnswerEditor{}
			p.notice = ""
		default:
			before := p.editor.text
			p.editor.key(msg)
			if p.editor.text != before {
				p.notice = ""
			}
		}
		m.refresh(false)
		return nil
	}
	switch pressed {
	case "left", "right":
		p.confirm = pressed == "right" && m.handoffReady(p)
	case "enter":
		if !m.handoffReady(p) {
			return nil
		}
		if !p.confirm {
			m.closePanel()
			return nil
		}
		return m.confirmHandoff(p)
	case "e":
		if m.handoffReady(p) {
			body := p.prepared.Body
			p.editor = &coreAnswerEditor{text: body, cursor: len(body)}
			p.rows = nil
			p.prepared, p.confirm, p.scroll = nil, false, 0
		}
	default:
		m.scrollPanel(&p.scroll, pressed, m.handoffRows(p), m.handoffActions(p))
		return nil
	}
	m.refresh(false)
	return nil
}

func (m *coreModel) confirmHandoff(p *coreHandoffPanel) tea.Cmd {
	m.reconcileHandoff()
	if !m.handoffReady(p) {
		m.refresh(false)
		return nil
	}
	request, result := p.params, p.prepared
	params := localipc.StartTurnParams{
		Workspace: request.Workspace, SessionID: &request.TreeID, Input: p.input,
		Driver: &request.Driver, Model: &request.Model, Provider: request.Provider, Mode: request.Mode, Role: p.selection.role,
		Effort: request.Effort, SystemPrompt: request.SystemPrompt, SubagentModel: request.SubagentModel,
		PromptLanguage: request.PromptLanguage, SkipHistoryMedia: request.SkipHistoryMedia, PermissionTier: request.PermissionTier,
		Handoff: &localipc.HandoffConfirmation{
			Confirmed: true, BaseSeq: result.BaseSeq, Body: result.Body, ConfirmationSHA256: result.ConfirmationSHA256,
		},
	}
	if plan := result.Plan; plan != nil {
		params.Handoff.Context = request.Context
		params.Handoff.Action = plan.Action
		params.Handoff.ConfirmNew = plan.Action == "replace"
	}
	m.setPanel(coreNoPanel)
	a := &coreSharedAttempt{input: p.input, selection: p.selection, instance: p.instance, meta: result.HandoffMetadata}
	if result.Plan != nil {
		a.action, a.context = result.Plan.Action, contextWithSkips(*request.Context, result.Plan)
		if route := result.Plan.Import; route != nil {
			a.mode, a.model, a.localReason = route.Mode, route.Model, route.Reason
		}
	}
	return m.sendTurn(params, p.selection, a)
}

type coreHandoffInfo struct {
	turn     coreRunView
	instance string
	state    string
	head     int64
	stop     context.CancelFunc
	loading  bool
	record   *localipc.TurnHandoffRecord
	notice   string
	scroll   int
}

type coreHandoffInfoReply struct {
	panel *coreHandoffInfo
	localipc.TurnHandoffResult
	err error
}

func (m *coreModel) openHandoffInfo() tea.Cmd {
	if a := m.pendingHandoffs[m.draftKey]; a != nil {
		return m.recheckHandoff(a)
	}
	if m.handoffInfo != nil {
		m.closePanel()
		return nil
	}
	if m.root.RunID == "" || !m.readyToWrite() {
		return nil
	}
	m.setPanel(coreNoPanel)
	return m.queryHandoffInfo(m.turnView(), 0)
}

func (m *coreModel) refreshHandoffInfo() tea.Cmd {
	p := m.handoffInfo
	if p == nil || p.turn != m.turnView() || !m.readyToWrite() || m.ctx.Err() != nil {
		return nil
	}
	if !p.loading && (p.record == nil || p.record.State == localipc.HandoffUnconfirmed ||
		(p.record.State == localipc.HandoffApplied && p.record.Effective.Seq > 0)) {
		return nil
	}
	return m.queryHandoffInfo(p.turn, p.scroll)
}

func (m *coreModel) queryHandoffInfo(turn coreRunView, scroll int) tea.Cmd {
	m.stopHandoffInfo()
	p := &coreHandoffInfo{turn: turn, notice: m.ui().text("正在读取交接详情", "Loading handoff details"), scroll: scroll}
	m.handoffInfo = p
	m.refresh(false)
	return m.readHandoffInfo(p)
}

func (m *coreModel) readHandoffInfo(p *coreHandoffInfo) tea.Cmd {
	ctx, stop := context.WithCancel(m.ctx)
	p.stop, p.loading = stop, true
	p.instance, p.head, p.state = m.client.Negotiated().InstanceID, m.root.HeadSeq, m.root.HandoffState
	c := m.client
	return func() tea.Msg {
		defer stop()
		result, err := c.GetTurnHandoff(ctx, p.turn.RunParams)
		return coreHandoffInfoReply{p, result, err}
	}
}

func (m *coreModel) stopHandoffInfo() {
	if p := m.handoffInfo; p != nil {
		p.stop()
		m.handoffInfo = nil
	}
}

func (m *coreModel) applyHandoffInfo(msg coreHandoffInfoReply) {
	p := msg.panel
	if p != m.handoffInfo && p != m.importInfo || p.turn != m.turnView() || !p.loading || p.instance != m.client.Negotiated().InstanceID {
		return
	}
	p.loading, p.record, p.notice = false, msg.Handoff, ""
	if p == m.handoffInfo {
		m.motion.openPanel()
	}
	switch {
	case msg.err != nil:
		p.notice = msg.err.Error()
	case p.record == nil:
		p.notice = m.ui().text("此轮无交接记录", "No handoff for this turn")
	case m.client.Negotiated().Supports(localipc.GroupCore) && !m.matchesSharedAttempt(p):
		if p.state == localipc.HandoffUnconfirmed && p.head == m.root.HeadSeq {
			outcome := m.handoffOutcomes[p.turn.RunParams]
			outcome.reason = "handoff_delivery_unconfirmed"
			outcome.summary = m.ui().text("回执与原请求不符 · 交接投递未确认，勿重发或改投", "Receipt mismatch · Delivery unconfirmed. Do not resend or redirect.")
			m.handoffOutcomes[p.turn.RunParams] = outcome
		}
		p.record = nil
		p.notice = m.ui().text("交接详情已失效或与原请求不符，请重新核实", "Handoff expired or mismatched. Verify again.")
	default:
		r := p.record
		m.observeHandoffOutcome(p.turn.RunParams, r.State, r.Effective)
		if r.State == localipc.HandoffUnconfirmed {
			m.checkSharedReceipt(p)
		}
		if r.Import != nil && (r.Import.Result != nil || r.State == localipc.HandoffUnconfirmed) {
			m.reportImport(p)
		}
	}
	if p == m.importInfo && p.record == nil {
		m.notice = m.ui().text("未能核实压缩结果，按 F7 查询原回执，勿重复发送", "Compression unverified. F7 for the original receipt. Do not resend.")
	}
	m.refresh(false)
}

type coreHandoffOutcome struct {
	state     string
	reason    string
	summary   string
	product   *localipc.HandoffImportResult
	effective localipc.HandoffBinding
}

// Committed outcomes survive reopening a view and replaying older rows on the
// same Core. A root_view carries the effective selection but no binding sequence.
func (m *coreModel) observeHandoffOutcome(turn localipc.RunParams, state string, effective localipc.HandoffBinding) bool {
	outcome := m.handoffOutcomes[turn]
	switch state {
	case localipc.HandoffApplied:
		if outcome.state != state {
			if outcome.state == localipc.HandoffUnconfirmed {
				outcome.summary = ""
			}
			outcome.state, outcome.reason, outcome.effective = state, "", localipc.HandoffBinding{}
		}
		if outcome.effective.Seq == 0 && effective.Seq > 0 {
			outcome.effective.Seq = effective.Seq
			if effective.Selection.Driver != "" {
				outcome.effective.Selection = effective.Selection
			}
		} else if outcome.effective.Selection.Driver == "" {
			outcome.effective.Selection = effective.Selection
		}
	case localipc.HandoffUnconfirmed:
		if outcome.state == "" {
			outcome.state, outcome.effective = state, effective
		}
	}
	if outcome.state == "" {
		return false
	}
	latest := turn.TreeID == m.root.TreeID && turn.RunID == m.binding.runID
	if latest && outcome.state == localipc.HandoffApplied && outcome.effective.Selection.Driver == "" {
		outcome.effective.Selection = m.binding.handoffTarget
	}
	if p := m.handoffInfo; p != nil && p.turn.RunParams == turn && p.record != nil {
		if outcome.state == localipc.HandoffApplied {
			p.record.Reason = ""
			if p.record.Import != nil && p.record.Import.Result == nil {
				p.record = nil
				p.notice = m.ui().text("交接已生效，压缩结果正在核实", "Handoff applied. Verifying compression.")
			} else if outcome.effective.Seq > 0 {
				if outcome.effective.Selection.Driver == "" {
					outcome.effective.Selection = p.record.Target
				}
				p.record.State = outcome.state
				p.record.Effective = outcome.effective
			}
		} else {
			p.record.State = outcome.state
			p.record.Effective = p.record.Source
		}
	}
	m.handoffOutcomes[turn] = outcome
	if outcome.effective.Selection.Driver == "" {
		// The application event may arrive after a source-only first screen.
		return false
	}
	if latest {
		m.binding.selection, m.binding.handoffState = outcome.effective.Selection, outcome.state
	}
	if turn == m.turnView().RunParams {
		m.root.Selection, m.root.HandoffState = outcome.effective.Selection, outcome.state
	}
	return true
}
