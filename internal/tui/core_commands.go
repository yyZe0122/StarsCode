package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

type coreWorkKind uint8

const (
	coreLoad coreWorkKind = iota
	coreStart
	coreCancel
	coreResume
	coreListSessions
	coreAnswer
	coreUpdateShared
	coreRewind
	coreCheckHandoff
	coreCheckConnect
	coreAgentAction
)

// There is one command that can replace the connection at a time. The stream
// can still render events during a write, but waits for its receipt to reconnect.
type coreWork struct {
	gen         uint64
	kind        coreWorkKind
	turn        coreRunView
	answer      coreInteractionKey
	group       *coreQuestionGroup
	starWrite   *starControlWrite
	agentWrite  *agentWrite
	agentPanel  *agentControlPanel
	input       string
	draftKey    string
	selection   coreTurnSelection
	prevRun     string
	head        int64
	source      localipc.HandoffSelection
	handoffBase int64 // confirmed tree head, zero for an ordinary start
	attempt     *coreSharedAttempt
	target      CoreTarget
	picker      *coreSessionPicker
	priorOutput []coreOutputBlock // retained by Update until an exact resume completes
	retryResume bool              // the lookup lost its transport while a write owned recovery
	stop        context.CancelFunc
	done        chan struct{}
	result      coreWorkResult // published by closing done
}

func (w *coreWork) allowsResume() bool { return w.kind == coreStart || w.kind == coreAnswer }

type coreWorkResult struct {
	client          *coreclient.Client
	connect         *coreConnectMsg
	rewind          localipc.CheckpointReply
	started         localipc.StartTurnResult
	check           *coreclient.HandoffCheck
	root            localipc.RootViewSnapshot
	binding         coreRootBinding
	list            localipc.ListRootsResult
	keepOutput      bool
	partial         bool
	replay          bool
	instanceChanged bool
	err             error
}

func (m *coreModel) begin(w *coreWork, fn func(context.Context) coreWorkResult) tea.Cmd {
	if w.kind == coreStart {
		m.forgetDraft(agentScope{m.cfg.Workspace, w.draftKey})
	}
	w.gen, w.done = m.gen, make(chan struct{})
	ctx := m.ctx
	if w.kind == coreLoad || w.kind == coreResume || w.kind == coreListSessions || w.kind == coreCheckConnect {
		ctx, w.stop = context.WithCancel(ctx)
	}
	if w.kind == coreResume && m.work != nil {
		// A workspace lookup can switch the view while a write owns recovery.
		m.resume = w
	} else {
		m.work = w
	}
	go func() {
		w.result = fn(ctx)
		close(w.done)
	}()
	return func() tea.Msg {
		// Even a superseded lookup must hand back any newly opened client.
		<-w.done
		return w
	}
}

func (m *coreModel) finishWork(w *coreWork) tea.Cmd {
	tr := m.ui().text
	follow := m.atOutputBottom()
	m.work = nil
	if w.stop != nil {
		w.stop()
	}
	r := w.result
	if w.kind == coreCheckConnect && r.client != nil {
		if r.client.Disconnected() {
			r.connect.outcome = connectOutcome{unknown: true, problem: tr("连接再次断开，请重新核实原请求", "Disconnected again. Verify the original request.")}
		}
		// A healthy main connection still owns its live subscriptions.
		if !m.client.Disconnected() || r.connect.outcome.unknown || !m.currentConnectJob(r.connect.job) {
			_ = r.client.Close()
			r.client = nil
		}
	}
	if (w.kind == coreStart || w.kind == coreCancel || w.kind == coreUpdateShared) && w.turn == m.turnView() ||
		w.kind == coreAnswer && w.answer.turn == m.turnView() && m.interactions.index(w.answer.Pending) >= 0 {
		m.motion.result(r.err == nil)
	}
	var listCmd, infoCmd tea.Cmd
	reconnected := r.client != nil && r.client != m.client
	if reconnected {
		m.detach()
		m.continuity = nil
		m.stopCatalog()
		m.recheckQuestionGroups(r.instanceChanged)
		if r.instanceChanged {
			m.attempt = nil
			clear(m.handoffOutcomes)
			m.stopHandoffInfo()
			if w.kind == coreResume && w.picker == m.sessions {
				// The active selection can report its result from the new instance.
				w.picker = nil
			}
			// A list that opened the new connection already queried that instance.
			if w.kind != coreListSessions || w.picker != m.sessions {
				m.stopSessions()
			}
			m.stopResume()
			m.treeSync = coreTreeSync{treeSeq: m.root.HeadSeq}
			if w.kind != coreLoad && m.root.RunID != "" {
				m.confirm = coreRunView{}
				m.phase = coreBlocked
				m.markRunUnavailable("run_unresolved")
			}
		}
		oldCaps, newCaps := m.client.Negotiated(), r.client.Negotiated()
		lostCandidates := oldCaps.Supports(localipc.GroupProfiles) && !newCaps.Supports(localipc.GroupProfiles)
		// Display grants change encoded page sizes and therefore the cursors
		// needed to reconstruct an evicted page at the same head.
		turnsChanged := m.client.ToolCallsNegotiated() != r.client.ToolCallsNegotiated() ||
			m.turnsCapable && (turnInputAllowed(oldCaps) != turnInputAllowed(newCaps) ||
				oldCaps.Supports(localipc.GroupProfiles) != newCaps.Supports(localipc.GroupProfiles))
		_ = m.client.Close()
		m.client = r.client
		if m.root.TreeKind == localipc.TreeKindWorkflow {
			m.confirm = coreRunView{}
			if r.instanceChanged || m.agentStarControls() {
				m.resetAgentCards()
			}
		}
		if w.kind == coreCheckConnect {
			m.connect.panel.client = m.client
			m.connect.panel.inspection = m.client.Negotiated().Allows(localipc.OfficialModelsDiscover)
		}
		if lostCandidates {
			// detach has invalidated all outstanding history and stream tokens.
			// A pinned resume may still hold a previous view's live blocks.
			w.priorOutput = nil
			if m.resume != nil {
				m.resume.priorOutput = nil
			}
			m.dropCandidateNotices()
		}
		if turnsChanged && (m.supportsRootHistory() || w.kind == coreLoad && !r.replay) {
			m.setHistoryHead(m.history.head)
			m.syncOutputSeam()
		}
		if p := m.sessions; p != nil {
			p.client = m.client
			if p.loading && p != w.picker {
				p.stop()
				listCmd = m.querySessions(p)
			}
		}
		if card := m.currentInteraction(); card != nil {
			if m.supportsInteractions() {
				card.retryDetail()
			} else {
				m.closePanel()
				m.notice = m.ui().unsupported()
			}
		}
		if w.kind != coreLoad && m.phase == coreReconnecting {
			m.phase = coreReady
		}
	}
	if w.kind == coreCheckConnect {
		return m.receiveConnect(*r.connect)
	}
	if w.agentWrite != nil && m.finishAgentWrite(w) {
		return listCmd
	}
	if w.kind == coreStart {
		if r.err != nil {
			m.restoreRejectedDraft(w)
		} else {
			m.consumeSelection(w)
			if w.gen != m.gen && w.draftKey == "" && m.draftKey != "" && w.gen == m.blankGen {
				m.moveBlankDraft(r.started.TreeID)
			}
		}
		if w.gen != m.gen && w.draftKey == m.draftKey {
			m.refresh(false)
		}
	}
	if w.starWrite != nil && m.holdAgentWrite(w, r.err) {
		return listCmd
	}
	if w.kind == coreAnswer {
		if w.group != nil {
			m.finishQuestionGroup(w, r.err)
		} else {
			m.finishInteractionAnswer(w.answer, r.err)
		}
		return listCmd
	}
	if w.gen == m.gen {
		switch w.kind {
		case coreLoad:
			m.finishLoad(r, m.output.blocks)
			infoCmd = m.refreshHandoffInfo()
		case coreResume:
			m.finishResume(w)
			follow = true
		case coreListSessions:
			if w.picker == m.sessions {
				m.finishSessions(w.picker, r.list, r.err)
			}
		case coreStart:
			if r.err == nil {
				var replayAfter int64
				if reconnected {
					replayAfter = w.handoffBase
				}
				m.acceptStart(r.started, w.prevRun, replayAfter)
			}
			infoCmd = m.finishSharedStart(w)
		case coreCheckHandoff:
			infoCmd = m.finishHandoffCheck(w)
		case coreRewind:
			m.notice = m.ui().rewindOutcome(r)
			if coreErrorCode(r.err) == localipc.CodeRunUnresolved {
				m.notice += " · " + m.ui().agentVerifyNotice()
			}
			m.target.RunID = ""
			m.setHistoryHead(0)
			m.resetOutput()
			m.phase = coreRebuilding
			m.detach()
		case coreUpdateShared:
			if w.turn == m.turnView() {
				if r.err == nil {
					m.notice = tr("共享资料已更新，按 F8 重新读取", "Shared material updated. Press F8 to reload.")
				} else {
					m.writeError(r.err, false)
				}
			}
		case coreCancel:
			if w.turn == m.turnView() && m.root.State == "running" {
				if r.err == nil {
					m.notice = tr("已请求取消", "Cancellation requested")
					if w.agentWrite != nil {
						m.notice += tr("，等待实际终态", ". Waiting for the final state.")
					}
				} else {
					// coreclient reports a lost write receipt as run_unresolved.
					m.cancelSent = coreErrorCode(r.err) == "run_unresolved"
					m.writeError(r.err, false)
				}
			}
		}
		m.refresh(follow)
	}
	return tea.Batch(listCmd, infoCmd)
}

func (m *coreModel) restoreRejectedDraft(w *coreWork) {
	tr := m.ui().text
	err := w.result.err
	code := coreErrorCode(err)
	current, late := w.draftKey == m.draftKey, w.gen != m.gen
	rejected := code != "" && code != "run_unresolved" && code != "protocol_error"
	draft := m.drafts[w.draftKey]
	if current {
		draft = m.input.Value()
	}
	// A late reply with an uncertain outcome leaves newer edits intact.
	var restored string
	if !late || rejected || draft == "" {
		restored = w.input
		if draft != "" {
			restored += "\n" + draft
		}
		if current {
			m.input.SetValue(restored)
			m.input.CursorEnd()
		} else {
			m.drafts[w.draftKey] = restored
		}
	}
	switch {
	case !current || late && code == "run_unresolved":
		m.unresolved[w.draftKey] = m.ui().coreTurnError(err, w.handoffBase != 0)
	case !late || code == string(driver.BindingMismatch) && w.draftKey != "" && w.draftKey == m.root.TreeID:
		m.writeError(err, w.handoffBase != 0)
	case rejected:
		m.notice = m.ui().coreTurnError(err, w.handoffBase != 0)
	}
	if w.handoffBase == 0 {
		return
	}
	switch code {
	case "handoff_delivery_unconfirmed":
		if current && !late {
			m.notice = tr("交接投递未确认，请重新打开会话后按 F7 核实，勿重复发送或改投", "Handoff delivery unconfirmed. Reopen the session and press F7 to verify. Do not resend or redirect.")
			m.phase = coreBlocked
			m.detach()
		}
	case "run_unresolved":
		if a := w.attempt; a != nil {
			a.check, a.prevRun = w.result.check, w.prevRun
			a.restored = restored
			m.pendingHandoffs[w.draftKey] = a
		}
		if late || !current {
			m.notice = fmt.Sprintf(tr("run_unresolved · 会话 %.8s… 的交接投递未确认", "run_unresolved · Handoff delivery unconfirmed for session %.8s…"), w.draftKey)
			m.refresh(false)
		}
	case "run_busy", string(driver.InvalidHandoff):
		notice := err.Error() + " · " + m.ui().handoffStale()
		if current {
			m.notice = notice
			if !late && !m.hasPanel() {
				// Require a return to the draft before another send.
				m.openPanel(notice)
			}
		} else {
			m.unresolved[w.draftKey] = notice
		}
	}
}

func (l uiLanguage) coreTurnError(err error, handoff bool) string {
	tr := l.text
	switch code := coreErrorCode(err); code {
	case "run_unresolved":
		if handoff {
			return l.handoffCheckNotice()
		}
		return err.Error()
	case "head_conflict", "invalid_cursor":
		return tr("共享资料已更新，请按 F8 重新读取 · ", "Shared material changed. Press F8 to reload · ") + code
	case "invalid_shared_context":
		return tr("共享资料或选排不可用，请核对权限、排除项和当前版本 · ", "Shared material or selection unavailable. Check permissions, exclusions and revision · ") + code
	case "handoff_delivery_unconfirmed":
		return tr("交接投递未确认，按 F7 核实原回执，勿重复发送或改投 · ", "Delivery unconfirmed. F7 checks the original receipt. Do not resend or redirect · ") + code
	case "handoff_context_overflow":
		return tr("交接超出上下文窗口，请减少资料或缩短问题 · ", "Handoff exceeds context window. Reduce material or shorten the question · ") + code
	case "handoff_resume_unverified":
		return tr("无法核实原线程末轮，交接暂停 · ", "Handoff paused. Could not verify the original thread’s last turn · ") + code
	case "handoff_history_unverified":
		return l.sharedReason(code) + " · " + code
	case "context_withdrawn":
		return tr("原线程含撤回资料，不能继续使用，外部已收到的副本无法抹去 · ", "The original thread contains withdrawn material and cannot be reused. External copies cannot be erased · ") + code
	case "profile_candidates_exhausted":
		return tr("角色候选已耗尽，请检查角色配置和可用额度 · ", "No profile candidates left. Check profile settings and available quota · ") + code
	case "session_archived":
		return tr("会话已归档，只能查看。请先恢复会话，或用 /new 新建会话 · ", "Archived session is read-only. Restore it or start a session with /new · ") + code
	case "session_binding_missing":
		return tr("缺少连接身份摘要，历史只读。请用 /new 新建会话 · ", "Connection identity missing. History is read-only. Start a session with /new · ") + code
	case "session_connection_changed":
		return tr("原连接已删除或变更，续聊暂停。可选择其他连接并确认文字交接，或恢复原连接。不会自动重发 · ", "Session paused. Original connection removed or changed. Restore it or confirm a text handoff to another connection. No automatic resend · ") + code
	case localipc.CodeResumeUnavailable:
		return tr("无法恢复原会话，问题未发送。请核对交接预览，确认后才会新开后端线程 · ", "Cannot resume. Question unsent. Review the handoff and confirm before opening a new backend thread · ") + code
	case string(driver.ResumeUnsupported):
		if handoff {
			return l.sharedReason(code) + " · " + code
		}
		return tr("程序不支持恢复会话，已有历史会保留。可换模型交接或用 /new 新建，不会自动重发 · ", "Program cannot resume sessions. History is preserved. Hand off to another model or use /new. No automatic resend · ") + code
	case "runtime_directory_error":
		return tr("无法使用本机 Codex 运行目录，请检查目录和访问权限 · ", "Cannot use the local Codex runtime directory. Check the path and permissions · ") + code
	case "official_permission_unavailable":
		return tr("官方程序未确认所选权限，请核对连接的权限模式和官方策略 · ", "The official program did not confirm permissions. Check the permission mode and program policy · ") + code
	default:
		return err.Error()
	}
}

func (m *coreModel) writeError(err error, handoff bool) {
	m.notice = m.ui().coreTurnError(err, handoff)
	switch coreErrorCode(err) {
	case "run_unresolved":
		m.detach()
		m.phase = coreBlocked
		m.markRunUnavailable("run_unresolved")
		return
	case string(driver.BindingMismatch):
		if m.root.TreeID != "" {
			m.detach()
			m.confirm = coreRunView{}
			m.phase = coreRebuilding
			return
		}
	}
	if m.stream == nil && m.canRedial(err) && m.phase == coreReady {
		m.phase = coreReconnecting
	}
}

func (m *coreModel) loadView() tea.Cmd {
	l := m.ui()
	phase, cfg, c := m.phase, m.cfg, m.client
	target, prior := m.target, m.root
	return m.begin(&coreWork{kind: coreLoad}, func(ctx context.Context) coreWorkResult {
		var r coreWorkResult
		var verifyRun string
		if phase == coreCheckingReceipt {
			verifyRun = prior.RunID
		}
		if phase != coreReconnecting {
			r = l.locateCoreView(ctx, c, cfg.Workspace, target, prior, verifyRun)
			if !cfg.Persistent || cfg.Redial == nil || !coreTransportLost(r.err) || ctx.Err() != nil {
				return r
			}
		}
		next, changed, err := l.redialCore(ctx, c, cfg.Redial)
		if err != nil {
			r.err = err
			return r
		}
		if phase == coreReconnecting && !changed &&
			c.ToolCallsNegotiated() == next.ToolCallsNegotiated() &&
			c.Negotiated().Supports(localipc.GroupProfiles) == next.Negotiated().Supports(localipc.GroupProfiles) {
			return coreWorkResult{client: next, replay: true}
		}
		if changed {
			verifyRun = prior.RunID
		}
		r = l.locateCoreView(ctx, next, cfg.Workspace, target, prior, verifyRun)
		r.client, r.instanceChanged = next, changed
		if changed && verifyRun != "" && r.err != nil {
			r.err = fmt.Errorf(l.text("run_unresolved: Core 已换代，无法确认轮次 %s: %w", "run_unresolved: Core instance changed. Cannot verify turn %s: %w"), verifyRun, r.err)
		}
		return r
	})
}

func redialCore(ctx context.Context, c *coreclient.Client, redial coreclient.Redial) (*coreclient.Client, bool, error) {
	return uiLanguage(false).redialCore(ctx, c, redial)
}

func (l uiLanguage) redialCore(ctx context.Context, c *coreclient.Client, redial coreclient.Redial) (*coreclient.Client, bool, error) {
	next, err := c.Reconnect(ctx, redial)
	if err != nil {
		return nil, false, fmt.Errorf(l.text("重新连接 Core: %w", "Reconnecting to Core: %w"), err)
	}
	if err := ctx.Err(); err != nil {
		_ = next.Close()
		return nil, false, err
	}
	return next, next.Negotiated().InstanceID != c.Negotiated().InstanceID, nil
}

func (m *coreModel) finishLoad(r coreWorkResult, priorOutput []coreOutputBlock) {
	m.partial = m.partial || r.partial
	if r.err != nil {
		m.phase = coreBlocked
		m.notice = r.err.Error()
		m.sealOutput()
		switch code := coreErrorCode(r.err); {
		case code == "not_found" || code == "run_unresolved":
			m.markRunUnavailable(code)
		case r.instanceChanged:
			m.markRunUnavailable("run_unresolved")
		}
		return
	}
	if !r.replay {
		focus := m.output.focus
		m.binding = r.binding
		m.setHistoryHead(r.root.HeadSeq)
		m.replaceRoot(r.root)
		latest := localipc.RunParams{TreeID: r.root.TreeID, RunID: r.binding.runID}
		m.observeHandoffOutcome(latest, r.binding.handoffState, localipc.HandoffBinding{Selection: r.binding.selection})
		if r.root.RunID != r.binding.runID {
			m.observeHandoffOutcome(m.turnView().RunParams, "", localipc.HandoffBinding{})
		}
		if r.keepOutput && priorOutput != nil && !m.supportsRootHistory() {
			// Status or a same-run root_view confirmed the current run. Keep its
			// known live blocks instead of discarding non-excerpt tool/thinking blocks.
			m.output.blocks, m.output.focus, m.output.reveal = priorOutput, focus, true
			m.output.indexFrom(0)
			if r.root.State != "running" {
				m.output.sealTail(m.width, &m.paintStats)
			}
		}
		if m.target.Continue && r.root.TreeID != "" {
			m.moveBlankSelection(r.root.TreeID)
		}
		m.switchDraft(r.root.TreeID)
		m.target.TreeID = r.root.TreeID
		m.target.Continue = false
	}
	m.phase = coreReady
}

func (m *coreModel) markRunUnavailable(state string) {
	m.binding.running = false
	if m.root.State == "running" {
		m.root.State = state
		m.replacePending(nil)
		m.sealOutput()
		m.confirm = coreRunView{}
	}
}

// The root query is also the workspace check. A run-specific status alone
// cannot authorize opening the tree or identify the owner of its projection.
func locateCoreView(ctx context.Context, c *coreclient.Client, workspace string, target CoreTarget, prior localipc.RootViewSnapshot, verifyRun string) coreWorkResult {
	return uiLanguage(false).locateCoreView(ctx, c, workspace, target, prior, verifyRun)
}

func (l uiLanguage) locateCoreView(ctx context.Context, c *coreclient.Client, workspace string, target CoreTarget, prior localipc.RootViewSnapshot, verifyRun string) coreWorkResult {
	var partial bool
	if target.Continue {
		latest, err := c.LatestRoot(ctx, localipc.LatestRootParams{Workspace: workspace})
		if err != nil || latest.RootID == "" {
			return coreWorkResult{err: err}
		}
		target.TreeID, partial = latest.RootID, latest.Partial
	}
	if target.TreeID == "" {
		return coreWorkResult{partial: partial}
	}
	wanted := target.RunID
	if wanted == "" {
		wanted = verifyRun
	}
	for attempt := 0; ; attempt++ {
		result, err := c.RootView(ctx, localipc.RootViewParams{Workspace: workspace, TreeID: target.TreeID})
		if err != nil {
			return coreWorkResult{partial: partial, err: err}
		}
		root := result.RootView
		if root.TreeID != target.TreeID {
			return coreWorkResult{partial: partial, err: errors.New("tui: root_view returned a different tree")}
		}
		r := coreWorkResult{
			root: root, partial: partial,
			binding: coreRootBinding{
				runID: root.RunID, selection: root.Selection,
				handoffState: root.HandoffState, running: root.State == "running",
			},
		}
		if wanted == "" || root.RunID == wanted {
			r.keepOutput = target.RunID != "" && prior.TreeID == root.TreeID && prior.RunID == root.RunID
			return r
		}
		status, _, err := c.Status(ctx, localipc.RunParams{TreeID: target.TreeID, RunID: wanted})
		if err != nil {
			return coreWorkResult{partial: partial, err: err}
		}
		if driver.TaskTerminal(status.State).Valid() {
			if target.RunID == "" {
				return r // the former run was confirmed, keep following the tree
			}
			r.root = olderCoreTurn(root, prior, wanted, status.State)
			r.keepOutput = prior.TreeID == root.TreeID && prior.RunID == wanted
			return r
		}
		if status.State != "running" || attempt != 0 {
			return coreWorkResult{partial: partial, err: localipc.Error{Code: "run_unresolved", Detail: fmt.Sprintf(l.text("无法确认轮次 %s 的首屏", "Cannot verify the initial view of turn %s"), wanted)}}
		}
		// The requested turn started between root_view and status. Read a
		// fresh projection, then check the exact status if it already ended.
	}
}

func olderCoreTurn(latest, prior localipc.RootViewSnapshot, runID, state string) localipc.RootViewSnapshot {
	if prior.TreeID != latest.TreeID || prior.RunID != runID {
		prior = localipc.RootViewSnapshot{TreeID: latest.TreeID, RunID: runID}
	}
	prior.TreeState = slices.Clone(prior.TreeState)
	for i, node := range prior.TreeState {
		if node.TaskID == prior.TreeID {
			prior.TreeState[i].State = state
		}
	}
	prior.State, prior.HeadSeq, prior.Pending = state, latest.HeadSeq, nil
	prior.TreeKind, prior.ArchivedAt = latest.TreeKind, latest.ArchivedAt
	if prior.HandoffState == localipc.HandoffPending {
		prior.HandoffState = localipc.HandoffUnconfirmed
	}
	return prior
}

func (m *coreModel) canRedial(err error) bool {
	return m.cfg.Persistent && m.cfg.Redial != nil && coreTransportLost(err)
}

func coreErrorCode(err error) string {
	var ipcErr localipc.Error
	if errors.As(err, &ipcErr) {
		return ipcErr.Code
	}
	return ""
}

func coreTransportLost(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, io.ErrClosedPipe) || errors.Is(err, io.ErrShortWrite) || errors.Is(err, net.ErrClosed)
}
