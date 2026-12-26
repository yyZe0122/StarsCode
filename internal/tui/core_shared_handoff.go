package tui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// Keep the submitted question until an authoritative outcome is available.
// A new preview always gets a new digest. Never replay a start confirmation.
type coreSharedAttempt struct {
	turn                localipc.RunParams
	instance, input     string
	meta                localipc.HandoffMetadata
	action, mode, model string
	localReason         string
	selection           coreTurnSelection
	context             localipc.HandoffContext
	check               *coreclient.HandoffCheck
	prevRun, restored   string
}

func contextWithSkips(ctx localipc.HandoffContext, plan *localipc.HandoffPlan) localipc.HandoffContext {
	ctx.Include, ctx.Exclude = slices.Clone(ctx.Include), slices.Clone(ctx.Exclude)
	for _, ref := range plan.Skipped {
		ctx.Include = removeSharedRef(ctx.Include, ref)
		if !slices.Contains(ctx.Exclude, ref) {
			ctx.Exclude = append(ctx.Exclude, ref)
		}
	}
	return ctx
}

func removeSharedRef(list []string, ref string) []string {
	if i := slices.Index(list, ref); i >= 0 {
		return slices.Delete(list, i, i+1)
	}
	return list
}

func (m *coreModel) finishSharedStart(w *coreWork) tea.Cmd {
	a := w.attempt
	if w.result.err == nil {
		if a != nil && w.result.started.RunID == m.root.RunID && w.result.started.TreeID == m.root.TreeID &&
			a.instance == m.client.Negotiated().InstanceID {
			a.turn = m.turnView().RunParams
			m.attempt = a
			if m.root.HandoffState == localipc.HandoffUnconfirmed {
				return m.refreshHandoffInfo()
			}
		}
		return nil
	}
	if !m.client.Negotiated().Supports(localipc.GroupCore) || w.turn != m.turnView() || m.hasPanel() ||
		a != nil && (a.instance != m.client.Negotiated().InstanceID || a.meta.Source.Selection != m.binding.selection) ||
		!m.readyToWrite() || m.input.Value() != w.input || w.selection != m.selections[m.draftKey] ||
		w.handoffBase != 0 && w.handoffBase != m.root.HeadSeq {
		return nil
	}
	switch code := coreErrorCode(w.result.err); code {
	case localipc.CodeResumeUnavailable:
		if w.handoffBase == 0 && w.head == m.root.HeadSeq && w.source == m.binding.selection && m.canCheckResume(w.selection) {
			return m.previewReplacement(w.input, w.selection, true)
		}
	case "context_withdrawn", "handoff_history_unverified":
		if a == nil && w.handoffBase == 0 && (code == "context_withdrawn" || m.root.Selection.Driver == "codex") {
			// Fresh is reserved for a failed live resume check with an unsent request.
			return m.openHandoff(w.input, w.selection)
		}
	case "handoff_resume_unverified":
		if a != nil && a.action == "resume" {
			return m.reprepareHandoff(a, w.input, "handoff_resume_unverified")
		}
	case "handoff_context_overflow":
		if a != nil && a.action != "" {
			return m.reprepareHandoff(a, w.input, "handoff_context_overflow")
		}
	}
	return nil
}

func (m *coreModel) matchesSharedAttempt(p *coreHandoffInfo) bool {
	r := p.record
	if r.BaseSeq != m.root.StartSeq-1 || r.State != m.root.HandoffState || r.Effective.Selection != m.root.Selection ||
		r.State == localipc.HandoffApplied && (r.Effective.Seq <= m.root.StartSeq || r.Effective.Seq > m.root.HeadSeq) ||
		r.State == localipc.HandoffUnconfirmed && p.head != m.root.HeadSeq ||
		r.Reason == localipc.HandoffNotSent && m.root.State != "failed" ||
		r.Import != nil && m.root.EffortLocked != nil && *m.root.EffortLocked {
		return false
	}
	if m.binding.runID == p.turn.RunID && (m.binding.selection != r.Effective.Selection ||
		m.binding.handoffTarget.BackendRef != "" && m.binding.handoffTarget != r.Target ||
		m.binding.compacted && (r.Import == nil || r.Import.Result == nil) ||
		m.binding.confirmation != "" && m.binding.confirmation != r.ConfirmationSHA256) {
		return false
	}
	// A sealed product cannot disappear or change on the terminal lookup.
	if product := m.handoffOutcomes[p.turn.RunParams].product; product != nil &&
		(r.Import == nil || r.Import.Result == nil || *product != *r.Import.Result) {
		return false
	}
	a := m.attempt
	if a == nil || a.turn != p.turn.RunParams {
		return true
	}
	return a.instance == p.instance && a.matches(r)
}

func (a *coreSharedAttempt) matches(r *localipc.TurnHandoffRecord) bool {
	// A newly opened target gets its backend reference only after confirmation.
	actual := r.HandoffMetadata
	if a.meta.Target.BackendRef == "" {
		actual.Target.BackendRef = ""
	}
	return a.meta == actual && (a.action == "replace") == (r.Import != nil) &&
		(r.Import == nil || a.mode == r.Import.Mode && a.model == r.Import.Model &&
			(a.mode != "local" || r.Import.Result == nil || r.Import.Result.Reason == a.localReason)) &&
		(r.Reason != "handoff_resume_unverified" && r.Reason != "handoff_history_unverified" || a.action == "resume")
}

const handoffCheckNotice = "run_unresolved · 交接结果未知，按 F7 核实原回执，勿重发或改投"

func (m *coreModel) recheckHandoff(a *coreSharedAttempt) tea.Cmd {
	if m.work != nil || m.resume != nil || m.phase != coreReady && m.phase != coreBlocked {
		return nil
	}
	m.setPanel(coreNoPanel)
	m.selectionNotice(m.ui().text("正在核对原交接回执", "Checking original handoff receipt"))
	client, dial := m.client, m.cfg.Redial
	reconnect := m.phase == coreBlocked && dial != nil
	w := &coreWork{kind: coreCheckHandoff, attempt: a, draftKey: m.draftKey, selection: a.selection, turn: m.turnView()}
	return m.begin(w, func(ctx context.Context) coreWorkResult {
		r := coreWorkResult{}
		if reconnect {
			next, changed, err := redialCore(ctx, client, dial)
			if err != nil {
				return coreWorkResult{err: localipc.Error{Code: localipc.CodeRunUnresolved}}
			}
			client, r.client, r.instanceChanged = next, next, changed
		}
		started, record, err := client.CheckHandoffStart(ctx, a.check)
		if err == nil && !a.matches(record) {
			err = localipc.Error{Code: localipc.CodeRunUnresolved}
		}
		r.started, r.err = started, err
		return r
	})
}

func (m *coreModel) finishHandoffCheck(w *coreWork) tea.Cmd {
	a, r := w.attempt, w.result
	if a != m.pendingHandoffs[w.draftKey] || coreErrorCode(r.err) == "run_unresolved" {
		m.notice = m.ui().handoffCheckNotice()
		return nil
	}
	delete(m.pendingHandoffs, w.draftKey)
	delete(m.unresolved, w.draftKey)
	if m.phase == coreBlocked {
		// The subscription may already have projected this start or a newer one.
		m.phase = coreRebuilding
	}
	if r.err != nil {
		m.notice = m.ui().coreTurnError(r.err, true)
		return nil
	}
	// Retire only the restored copy. Edits made during verification belong
	// to the following turn and are never submitted by a receipt lookup.
	if a.restored != "" && m.input.Value() == a.restored {
		m.input.SetValue(strings.TrimPrefix(strings.TrimPrefix(a.restored, a.input), "\n"))
		m.input.CursorEnd()
	}
	m.consumeSelection(w)
	m.notice = m.ui().text("已核实原轮次，交接签收以 F7 详情为准", "Original turn verified. Check F7 for delivery.")
	m.acceptStart(r.started, a.prevRun, a.meta.BaseSeq)
	return m.finishSharedStart(w)
}

const importIncomplete = "import_incomplete"

func unsentHandoff(reason string) bool {
	return reason == localipc.HandoffNotSent || reason == "handoff_resume_unverified" || reason == "handoff_context_overflow" || reason == importIncomplete
}

func (m *coreModel) checkSharedReceipt(p *coreHandoffInfo) {
	r := p.record
	if !m.client.Negotiated().Supports(localipc.GroupCore) || r.State != localipc.HandoffUnconfirmed ||
		p.head != m.root.HeadSeq || !m.handoffBoundary() || m.root.HandoffState != r.State ||
		m.root.State != "failed" && m.root.State != "cancelled" || r.Source != r.Effective || r.Source.Selection != m.binding.selection {
		return
	}
	a := m.attempt
	original := a != nil && a.turn == p.turn.RunParams && a.meta.ConfirmationSHA256 == r.ConfirmationSHA256 && a.instance == p.instance
	reason := r.Reason
	if reason == localipc.HandoffNotSent && !original {
		return
	}
	if reason == "" {
		reason = "handoff_delivery_unconfirmed"
		if original && r.Import != nil && r.Import.Result == nil {
			reason = importIncomplete
		}
	}
	outcome := m.handoffOutcomes[p.turn.RunParams]
	if outcome.reason == "" {
		outcome.reason = reason
		m.handoffOutcomes[p.turn.RunParams] = outcome
	}
	if outcome.reason != reason || !unsentHandoff(reason) {
		outcome.reason = "handoff_delivery_unconfirmed"
		m.handoffOutcomes[p.turn.RunParams] = outcome
		p.notice = m.ui().text("交接投递未确认，请核实原回执，勿重发或改投", "Delivery unconfirmed. Check original receipt. Do not resend or redirect.")
		return
	}
	if !original {
		return
	}
	if m.input.Value() == "" && m.selections[m.draftKey] == (coreTurnSelection{}) {
		m.input.SetValue(a.input)
		m.input.CursorEnd()
		m.saveSelection(m.draftKey, a.selection)
		p.notice = m.ui().text("未投递，已恢复原问题与目标", "Not delivered. Original question and target restored.")
	} else if m.input.Value() != a.input || m.selections[m.draftKey] != a.selection {
		p.notice = m.ui().text("未投递，已保留较新的草稿和选择。清空后重开详情可恢复原问题", "Not delivered. Newer draft and choices retained. Clear them and reopen details to restore the original question.")
	}
	if p == m.importInfo {
		m.notice = p.notice
	}
}

func (m *coreModel) canRetryHandoff(p *coreHandoffInfo) bool {
	a := m.attempt
	return a != nil && p.record != nil && p == m.handoffInfo &&
		a.turn == p.turn.RunParams && p.turn == m.turnView() && p.head == m.root.HeadSeq &&
		a.instance == p.instance && a.instance == m.client.Negotiated().InstanceID &&
		p.record.State == localipc.HandoffUnconfirmed && m.matchesSharedAttempt(p) && unsentHandoff(m.handoffOutcomes[a.turn].reason) &&
		m.root.HandoffState == p.record.State && m.handoffBoundary() && m.readyToWrite() &&
		a.input == m.input.Value() && a.selection == m.selections[m.draftKey] && m.client.Negotiated().Supports(localipc.GroupCore)
}

func (m *coreModel) retryHandoff(p *coreHandoffInfo) tea.Cmd {
	if !m.canRetryHandoff(p) {
		return nil
	}
	a := m.attempt
	return m.reprepareHandoff(a, a.input, m.handoffOutcomes[a.turn].reason)
}

func (m *coreModel) reprepareHandoff(a *coreSharedAttempt, input, reason string) tea.Cmd {
	choices := a.context
	// A failed replacement retains the live check that authorized fresh.
	// Withdrawal and ordinary budget failures do not create that authority.
	if reason == "handoff_resume_unverified" {
		choices.Fresh = true
	}
	return m.prepareSwitch(input, a.selection, &choices)
}

func sharedReason(code string) string {
	return uiLanguage(false).sharedReason(code)
}

func (l uiLanguage) sharedReason(code string) string {
	switch code {
	case "context_withdrawn":
		return l.text("原线程已收到撤回资料，无法抹去外部副本", "The original thread received withdrawn material. External copies cannot be erased.")
	case localipc.CodeResumeUnavailable:
		return l.text("接手方无法恢复原会话，即使使用同一模型也将新开后端线程", "The recipient cannot resume the original session. A new backend thread is required even with the same model.")
	case "resume_unsupported":
		return l.text("切回时，接手方无法核实原线程末轮。普通续聊按原会话的恢复能力处理", "The recipient cannot verify the previous thread’s last turn. Normal continuation depends on that session’s resume support.")
	case "resume_point_missing":
		return l.text("缺少可靠的原线程末轮记录", "Missing reliable record of the original thread’s last turn")
	case "handoff_resume_unverified":
		return l.text("无法核实原线程末轮，可能已改动、回退或无法找到", "Could not verify the original thread’s last turn. It may have changed, been rolled back or disappeared.")
	case "handoff_history_unverified":
		return l.text("Codex 已签收交接，但原线程历史未通过核验。请勿重发原问题，核对资料后可确认新开线程", "Codex acknowledged handoff but the thread history could not be verified. Do not resend. Review the material before confirming a new thread.")
	case "handoff_context_overflow":
		return l.text("窗口不足，请减少资料或缩短问题", "Insufficient context. Reduce material or shorten the question.")
	case localipc.HandoffNotSent:
		return l.text("交接在发送前失败，请重新预览并确认", "Handoff failed before sending. Preview and confirm again.")
	case "handoff_delivery_unconfirmed":
		return l.text("交接投递未确认，勿重复发送或改投", "Delivery unconfirmed. Do not resend or redirect.")
	}
	return ""
}
