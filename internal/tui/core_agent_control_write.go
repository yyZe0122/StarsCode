package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const agentVerifyNotice = "结果待核实 · F9 查看原请求，R 只查回执，勿重发或改投"

type agentScope struct{ workspace, tree string }

// Locks belong to the original business target, independently of the panel,
// stream and the connection that eventually serves a receipt lookup.
type agentWrite struct {
	agentScope
	epoch                  uint64
	receipt                coreclient.AgentControlReceipt
	run, label, task, item string
	admission, head        int64
	// Only the in-memory composer can take back rejected or withdrawn text.
	text      string
	shown     bool
	notice    string
	selection coreTurnSelection
	chat      *chatMediaDraft
	step      *chatMediaStep
}

func (w *agentWrite) method() string { return w.receipt.Key().Method }

func (w *agentWrite) editsTree() bool {
	return w.method() == localipc.UpdateSharedContext || w.method() == localipc.RewindApply
}

func (m *coreModel) agentScope() agentScope { return agentScope{m.cfg.Workspace, m.draftKey} }

func (m *coreModel) agentSessionLocked(workspace, tree string) bool {
	return slices.ContainsFunc(m.agentControl.pending, func(w *agentWrite) bool {
		return w.agentScope == (agentScope{workspace, tree})
	})
}

func (m *coreModel) treeEditBlock() string {
	if m.pendingHandoffs[m.root.TreeID] != nil {
		return m.ui().handoffCheckNotice()
	}
	if m.agentSessionLocked(m.cfg.Workspace, m.root.TreeID) {
		return m.ui().agentVerifyNotice()
	}
	return m.sessionReadOnlyReason()
}

func (m *coreModel) agentStartBlocked() bool {
	for _, w := range m.agentControl.pending {
		if w.agentScope == m.agentScope() {
			switch w.method() {
			case "start_turn", localipc.SteerTurn, localipc.WithdrawSteer, localipc.ResolveRootRun, localipc.UpdateSharedContext, localipc.RewindApply,
				localipc.MediaUpload, localipc.MediaUploadBegin, localipc.MediaUploadChunk, localipc.MediaUploadCommit:
				return true
			}
		}
	}
	return false
}

func (m *coreModel) agentInteractionLock(k coreInteractionKey) *agentWrite {
	for _, w := range m.agentControl.pending {
		if w.workspace == m.cfg.Workspace && w.tree == k.turn.TreeID && w.run == k.turn.RunID &&
			w.method() == "answer_"+k.Kind && w.task == k.TaskID && w.item == k.ID {
			return w
		}
	}
	return nil
}

func (m *coreModel) agentWriteConflict(next *agentWrite) *agentWrite {
	for _, w := range m.agentControl.pending {
		if w.agentScope != next.agentScope {
			continue
		}
		if w.editsTree() || next.editsTree() || w.method() == localipc.ResolveRootRun || next.method() == localipc.ResolveRootRun {
			return w
		}
		switch next.method() {
		case "start_turn", localipc.SteerTurn:
			switch w.method() {
			case "start_turn", localipc.SteerTurn, localipc.WithdrawSteer:
				return w
			}
		case localipc.WithdrawSteer:
			if w.method() == localipc.SteerTurn && w.receipt.Key().RequestID == next.item {
				return w
			}
		}
		if w.run != next.run {
			continue
		}
		if w.method() == "cancel_run" || next.method() == "cancel_run" && w.method() == localipc.CancelTask ||
			w.method() == next.method() && w.task == next.task && w.admission == next.admission && w.item == next.item {
			return w
		}
		if w.method() == localipc.CancelTask && next.task != "" && (slices.Contains(m.interactionPath(next.task), w.task) ||
			next.method() == localipc.CancelTask && slices.Contains(m.interactionPath(w.task), next.task)) {
			seq := m.tasks.executions[w.task].admission
			if next.task == w.task {
				seq = next.admission
			}
			if seq == 0 || seq == w.admission {
				return w
			}
		}
	}
	return nil
}

// This path is separate from StartTurnChecked. Only a confirmed handoff may
// enter the latter's reconnect-and-check flow from the ordinary composer.
func (m *coreModel) startAgentTurn(params localipc.StartTurnParams, selection coreTurnSelection) tea.Cmd {
	if m.agentStartBlocked() {
		m.selectionNotice(m.ui().agentVerifyNotice())
		return nil
	}
	if !m.readyToWrite() || m.busy() || m.sessionReadOnly() || m.root.TreeKind == localipc.TreeKindWorkflow ||
		params.Workspace != m.cfg.Workspace || m.draftKey != m.root.TreeID || params.SessionID == nil && m.draftKey != "" ||
		params.SessionID != nil && *params.SessionID != m.draftKey {
		return nil
	}
	if m.chatMediaDraft() != nil {
		return m.reviewChatMediaTurn(params, selection)
	}
	if params.HasAttachments() || params.SkipHistoryMedia != nil {
		m.selectionNotice(m.ui().text("请先在 F1 媒体核对本轮范围", "Review this turn in F1 → Media first."))
		return nil
	}
	return m.submitAgentTurn(m.client, params, selection, nil)
}

func (m *coreModel) submitAgentTurn(c *coreclient.Client, params localipc.StartTurnParams, selection coreTurnSelection, chat *chatMediaDraft) tea.Cmd {
	w := &coreWork{kind: coreStart, turn: m.turnView(), input: params.Input, draftKey: m.draftKey, selection: selection,
		prevRun: m.root.RunID, head: m.root.HeadSeq, source: m.binding.selection}
	a := &agentWrite{agentScope: m.agentScope(), run: w.prevRun, head: w.head,
		label: m.ui().text("发送普通轮次", "Send chat turn"), text: params.Input, selection: selection, chat: chat}
	if chat != nil {
		a.label = fmt.Sprintf(m.ui().text("发送普通轮次 · %s · 附件 %d", "Send chat turn · %s · Attachments %d"), *params.Model, len(chat.files))
	}
	return m.beginAgentWriteOn(c, w, params, a)
}

func (m *coreModel) cancelAgentRun() tea.Cmd {
	if !m.canCancel() || m.confirm != m.turnView() || m.sessionReadOnly() || m.root.TreeKind == localipc.TreeKindWorkflow {
		return nil
	}
	m.confirm = coreRunView{}
	turn := m.turnView()
	return m.beginAgentWrite(&coreWork{kind: coreCancel, turn: turn}, turn.RunParams,
		&agentWrite{agentScope: agentScope{m.cfg.Workspace, turn.TreeID}, run: turn.RunID, label: m.ui().text("取消整轮及活动子任务", "Cancel entire turn and active subtasks")})
}

func (m *coreModel) answerAgentInteraction(card *coreInteractionCard, value string) tea.Cmd {
	k := card.key
	if m.sessionReadOnly() || !m.agentRunLive() || m.inCancelledScope(k.TaskID) || !slices.Contains(m.root.Pending, k.Pending) ||
		!m.client.Negotiated().Allows(localipc.GetInteraction) {
		card.notice = m.ui().text("请等待会话和任务树同步后再核实本项", "Wait for the session and task tree to sync, then verify this item.")
		m.refresh(false)
		return nil
	}
	a := &agentWrite{agentScope: agentScope{m.cfg.Workspace, k.turn.TreeID}, run: k.turn.RunID, task: k.TaskID, item: k.ID, label: m.ui().interactionName(k.Pending),
		admission: card.detail.Lineage[len(card.detail.Lineage)-1].AdmissionSeq}
	w := &coreWork{kind: coreAnswer, turn: k.turn, answer: k}
	if k.Kind == localipc.ApprovalKind {
		a.label += " · " + value
		return m.beginAgentWrite(w, localipc.ApprovalParams{TreeID: a.tree, TaskID: a.task, ApprovalID: k.ID, Decision: value}, a)
	}
	return m.beginAgentWrite(w, localipc.QuestionParams{TreeID: a.tree, TaskID: a.task, QuestionID: k.ID, Answer: value}, a)
}

func (m *coreModel) beginAgentWrite(w *coreWork, params any, a *agentWrite) tea.Cmd {
	return m.beginAgentWriteOn(m.client, w, params, a)
}

func (m *coreModel) beginAgentWriteOn(c *coreclient.Client, w *coreWork, params any, a *agentWrite) tea.Cmd {
	dedicated := c != m.client
	reject := func(note string) tea.Cmd {
		if dedicated {
			_ = c.Close()
		}
		if p := w.agentPanel; p != nil {
			p.note, p.armed = note, false
		} else if card := m.currentInteraction(); card != nil {
			card.notice = note
		}
		m.selectionNotice(note)
		return nil
	}
	if m.work != nil || m.resume != nil || a.workspace != m.cfg.Workspace ||
		dedicated && (c.Disconnected() || m.client.Disconnected() || c.Negotiated().InstanceID != m.client.Negotiated().InstanceID || !c.Negotiated().Supports(localipc.GroupMedia)) {
		return reject(m.ui().text("连接或目标已变化，未提交", "Connection or target changed. Nothing submitted."))
	}
	attempt, err := c.PrepareAgentControl(params)
	if err != nil {
		return reject(m.ui().text("请求或权限无效，未提交 · ", "Invalid request or permissions. Nothing submitted · ") + coreErrorCode(err))
	}
	a.receipt = attempt.Receipt()
	if m.agentWriteConflict(a) != nil {
		return reject(m.ui().agentVerifyNotice())
	}
	a.epoch = m.agentControl.epoch
	m.agentControl.pending = append(m.agentControl.pending, a)
	w.agentWrite = a
	m.notice = ""
	switch w.kind {
	case coreStart:
		m.input.Reset()
	case coreCancel:
		m.cancelSent = true
	case coreAgentAction:
		w.agentPanel.showReceipt(a)
	case coreUpdateShared:
		m.setPanel(coreNoPanel)
		m.notice = m.ui().text("正在更新共享资料", "Updating shared context")
	case coreRewind:
		m.rewind.writing = true
		m.rewind.plan = localipc.CheckpointReply{}
		m.rewind.turns = nil
	}
	redial, persistent := m.cfg.Redial, m.cfg.Persistent
	cmd := m.begin(w, func(ctx context.Context) coreWorkResult {
		if dedicated {
			defer c.Close()
		}
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		result, err := attempt.WriteOnce(ctx)
		if e, ok := err.(localipc.Error); ok && e.Detail != "" &&
			(privateText(e.Detail) || starUnsafe(e.Detail, false) || a.selection.systemPrompt != nil || a.text != "" && strings.Contains(e.Detail, a.text)) {
			e.Detail = ""
			err = e
		}
		r := coreWorkResult{started: result.Started, rewind: result.Rewind, err: err}
		// The writer still owns transport recovery. Reconnect only for
		// reads on this instance. Never replay the command or its arguments.
		if !dedicated && persistent && redial != nil && c.Disconnected() && ctx.Err() == nil && coreErrorCode(err) == localipc.CodeRunUnresolved {
			next, changed, dialErr := redialCore(ctx, c, redial)
			if dialErr == nil {
				if changed {
					_ = next.Close()
				} else {
					r.client = next
				}
			}
		}
		return r
	})
	m.refresh(false)
	return cmd
}

// A late write never changes a replacement view or releases its lock. A
// matching live start/answer/cancel continues through the ordinary UI code.
func (m *coreModel) finishAgentWrite(w *coreWork) bool {
	a, p := w.agentWrite, w.agentPanel
	err, started := w.result.err, w.result.started
	code := coreErrorCode(err)
	if w.kind == coreRewind {
		if w.gen != m.gen || m.rewind == nil || !m.rewind.writing {
			return true
		}
		m.closePanel()
	}
	if a.workspace != m.cfg.Workspace || a.receipt.Key().OriginInstance != m.client.Negotiated().InstanceID {
		return true
	}
	tree := m.draftKey
	if w.kind == coreAnswer || w.kind == coreCancel {
		tree = m.root.TreeID
	}
	sameTurn := w.turn == m.turnView() || w.kind == coreStart && err == nil && started.TreeID == m.root.TreeID && started.RunID == m.root.RunID
	current := w.gen == m.gen && a.epoch == m.agentControl.epoch && a.tree == tree && sameTurn &&
		(p == nil || p.current(m) && p.receipt == a)
	unknown := err != nil && (code == "" || code == localipc.CodeRunUnresolved)
	if current && unknown && w.kind == coreRewind && !m.client.Disconnected() {
		// Refresh the affected history even if the write is still locked.
		return false
	}
	if !current || unknown {
		m.holdAgentControl(w, current, unknown)
		return true
	}
	m.removeAgentWrite(a)
	if err == nil {
		m.consumeChatMedia(a)
	} else if a.chat != nil {
		// Keep the draft and staged IDs. A media rejection must never
		// open an automatic text-only replacement or handoff preview.
		if w.input != "" {
			m.restoreRejectedDraft(w)
		} else {
			m.writeError(err, false)
		}
		if len(a.chat.files) > 0 {
			m.notice = a.chat.progress(m.ui()) + m.ui().text(" · 发轮未受理 · ", " · Turn rejected · ") + m.notice
		}
		m.motion.result(false)
		m.refresh(false)
		return true
	}
	if w.kind != coreAgentAction {
		if code == localipc.CodeCancelled {
			w.result.err = localipc.Error{RequestID: a.receipt.Key().RequestID, Code: code, Detail: m.ui().text("未提交，请核实连接和目标后再操作", "Nothing submitted. Check connection and target before proceeding.")}
		}
		return false
	}
	m.settleAgentControl(p, a, w.result)
	return true
}

// The original request stays locked even when its old view has gone away.
// Keep draft ownership and read-only reconciliation separate from unlocking.
func (m *coreModel) holdAgentControl(w *coreWork, current, unknown bool) {
	a := w.agentWrite
	notice := "run_unresolved · " + m.ui().agentVerifyNotice()
	switch w.kind {
	case coreStart:
		if w.result.err == nil {
			if w.gen == m.blankGen && a.tree == "" && m.draftKey != "" {
				m.consumeSelection(w)
				// A destination already opened and edited independently wins.
				// Keep the follow-up on the blank page in that case.
				if target := w.result.started.TreeID; m.agentDraftText(target) == "" {
					m.moveBlankDraft(target)
				}
			}
		} else if a.tree != m.draftKey {
			a.shown = !unknown || m.drafts[a.tree] == ""
			m.restoreRejectedDraft(w)
			a.notice = m.unresolved[a.tree]
		} else if current && m.input.Value() == "" {
			m.restoreAgentText(a)
			a.shown = true
		}
	case coreAnswer:
		if w.answer.turn != m.turnView() {
			m.finishInteractionAnswer(w.answer, w.result.err)
			if unknown && w.answer.turn.RunParams != m.turnView().RunParams {
				a.notice = m.unresolved[a.tree]
			}
			return
		}
		notice = m.ui().text("run_unresolved · 应答结果未知 · F9 核实原请求", "run_unresolved · Unknown answer outcome · F9 verify original request")
	}
	if !current {
		return
	}
	if m.client.Disconnected() && m.cfg.Persistent && m.cfg.Redial != nil {
		// A failed dial or replacement cannot confirm an active turn.
		// Keep the old receipt available for an explicit reopen or F9.
		m.detach()
		m.phase = coreBlocked
		m.markRunUnavailable(localipc.CodeRunUnresolved)
	}
	m.notice = notice
	if p := w.agentPanel; p != nil {
		p.note = m.ui().text("结果未知，R 只查原回执", "Unknown outcome. R checks the original receipt only.")
	}
	m.refresh(false)
}

func (m *coreModel) removeAgentWrite(a *agentWrite) {
	s := &m.agentControl
	s.pending = slices.DeleteFunc(s.pending, func(w *agentWrite) bool { return w == a })
	if a.notice != "" && a.workspace == m.cfg.Workspace && m.unresolved[a.tree] == a.notice {
		delete(m.unresolved, a.tree)
	}
}

// An uncertain start may be shown in an otherwise empty editor. The lock
// excludes it from saved drafts. Remove only that copy, preserving later edits.
func (m *coreModel) settleAgentDraft(a *agentWrite, keep bool) {
	if !keep {
		m.consumeSelection(&coreWork{draftKey: a.tree, selection: a.selection})
	}
	if a.text == "" {
		return
	}
	text := m.agentDraftText(a.tree)
	if keep {
		if a.shown && strings.Contains(text, a.text) {
			return
		}
		if text != "" {
			text = "\n" + text
		}
		m.setAgentDraftText(a.tree, a.text+text)
	} else if a.shown && text == a.text {
		m.setAgentDraftText(a.tree, "")
	}
}

func (m *coreModel) agentDraftText(tree string) string {
	if tree == m.draftKey {
		return m.input.Value()
	}
	return m.drafts[tree]
}

func (m *coreModel) setAgentDraftText(tree, text string) {
	if tree == m.draftKey {
		m.input.SetValue(text)
		m.input.CursorEnd()
	} else {
		m.drafts[tree] = text
	}
}

func (m *coreModel) restoreAgentText(a *agentWrite) {
	if a.text == "" || a.workspace != m.cfg.Workspace {
		return
	}
	text := m.agentDraftText(a.tree)
	if text != "" {
		text += "\n"
	}
	m.setAgentDraftText(a.tree, text+a.text)
}

// No implicit navigation, retry or redirection on a receipt read. In
// particular a successful start never clears edits made after submission.
func (m *coreModel) settleAgentControl(p *agentControlPanel, a *agentWrite, r coreWorkResult) {
	started, err := r.started, r.err
	p.receipt, p.review, p.manual, p.armed, p.scroll = nil, nil, false, false, 0
	p.steers = localipc.TurnSteersResult{}
	p.note = a.label + m.ui().text(" · 已确认", " · Confirmed")
	sameRun := a.tree == m.root.TreeID && a.run == m.root.RunID
	switch a.method() {
	case "start_turn":
		m.settleAgentDraft(a, err != nil)
		if err == nil {
			m.consumeChatMedia(a)
			p.note = m.ui().text("已受理，请从会话列表打开原树", "Accepted. Open the original tree from sessions.")
			p.result = m.ui().text("树 ", "Tree ") + started.TreeID + m.ui().text(" · 轮 ", " · Turn ") + started.RunID
		}
	case "answer_approval", "answer_question":
		if sameRun && (err == nil || coreErrorCode(err) == localipc.CodeInteractionNotPending) {
			m.expireInteraction(localipc.Pending{Kind: a.method()[len("answer_"):], TaskID: a.task, ID: a.item})
		}
	case "cancel_run", localipc.CancelTask:
		if a.method() == "cancel_run" && sameRun {
			m.cancelSent = err == nil && m.root.State == "running"
		}
		p.note = m.ui().text("取消已受理，等待实际终态", "Cancellation accepted. Awaiting final state.")
		if a.method() == localipc.CancelTask {
			p.execution = a
			if err == nil {
				m.agentControl.lastCancel = a
			}
		}
	case localipc.ResolveRootRun:
		m.sessionBook.invalidate(a.workspace)
		p.note = m.ui().text("裁决已记录，重新打开原会话后再续聊", "Outcome recorded. Reopen the original session before continuing.")
	case localipc.RewindApply:
		p.note = m.ui().rewindOutcome(r)
	case localipc.UpdateSharedContext:
		p.note = m.ui().text("共享资料已更新，回原会话按 F8 重新读取", "Shared context updated. Press F8 in the original session to reload.")
	case localipc.SteerTurn:
		if err == nil {
			delete(m.agentControl.drafts, a.agentScope)
			p.note = m.ui().text("引导已受理，R 查看实际投递状态", "Guidance accepted. R for delivery status.")
			p.result = m.ui().text("引导 ID ", "Guidance ID ") + a.receipt.Key().RequestID
		}
	case localipc.WithdrawSteer:
		if err == nil && a.text != "" {
			m.restoreAgentText(a)
			p.note = m.ui().text("已撤回并追加到原会话草稿，未发送", "Withdrawn and appended to original draft. Nothing sent.")
		}
	}
	if err != nil {
		switch code := coreErrorCode(err); code {
		case localipc.CodeCancelled:
			p.note = m.ui().text("未提交，请核实连接和目标后再操作", "Nothing submitted. Check connection and target before proceeding.")
		case localipc.CodeInteractionNotPending:
			p.note = m.ui().text("原待项已失效或被其他端处理，本笔未生效", "Item expired or handled elsewhere. No change.")
		case localipc.CodeHeadConflict, localipc.CodeSteerStale, localipc.CodeSteerNotWithdrawable:
			p.note = m.ui().text("目标已变化，请重新读取 · ", "Target changed. Reload · ") + code
		default:
			p.note = m.ui().text("本笔未生效 · ", "Request had no effect · ") + code
		}
		if a.chat != nil && len(a.chat.files) > 0 {
			p.note = a.chat.progress(m.ui()) + " · " + p.note
		}
	}
	m.motion.result(err == nil)
	m.notice = p.note
	m.refresh(false)
}

func (m *coreModel) agentCancelNotice() string {
	if m.root.TreeKind == localipc.TreeKindWorkflow {
		return m.ui().text("取消当前轮？再按 Esc 或 Enter 确认", "Cancel current turn? Press Esc again or Enter to confirm.")
	}
	return fmt.Sprintf(m.ui().text("树 %s · 取消整轮 %s 及所有活动子任务？不会撤销已有改动。再按 Esc 或 Enter 确认", "Tree %s · Cancel turn %s and all active subtasks? Existing changes remain. Press Esc again or Enter to confirm."), m.root.TreeID, m.root.RunID)
}
