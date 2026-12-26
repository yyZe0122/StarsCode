package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func (m *coreModel) stopImport() {
	if p := m.importInfo; p != nil {
		p.stop()
		m.importInfo = nil
	}
}

// The private event carries no result. Read it once per delivery state,
// independently of the F7 panel and without interrupting an approval.
func (m *coreModel) checkImport() tea.Cmd {
	state := m.root.HandoffState
	if state == "" || m.root.RunID != m.binding.runID || !m.readyToWrite() || !m.client.Negotiated().Supports(localipc.GroupCore) {
		return nil
	}
	turn := m.turnView()
	if p := m.importInfo; p != nil && p.turn == turn && p.state == state {
		return nil
	}
	a := m.attempt
	if !m.binding.compacted && (state == localipc.HandoffPending || a != nil && a.action != "replace") {
		return nil
	}
	if state == localipc.HandoffApplied && m.handoffOutcomes[turn.RunParams].summary != "" {
		return nil
	}
	m.stopImport()
	m.importInfo = &coreHandoffInfo{turn: turn}
	return m.readHandoffInfo(m.importInfo)
}

func (l uiLanguage) importReason(reason string) string {
	switch reason {
	case "empty":
		return l.text("没有可压缩资料", "No material to compress")
	case "unavailable":
		return l.text("压缩模型或调用预算不可用", "Compression model or call budget unavailable")
	case "failed":
		return l.text("压缩模型调用失败", "Compression model call failed")
	case "invalid":
		return l.text("模型摘要不可用", "Model summary unavailable")
	case "overflow":
		return l.text("压缩输入或摘要超出窗口", "Input or summary exceeds context window")
	}
	return ""
}

func (l uiLanguage) importRoute(mode, model, reason string) string {
	if mode == "model" {
		return l.text("模型压缩 · ", "Model compression · ") + model
	}
	if reason != "" {
		return l.text("本地精简 · ", "Local compression · ") + l.importReason(reason)
	}
	return l.text("本地精简", "Local compression")
}

func (l uiLanguage) importResult(v *localipc.HandoffImport) string {
	r := v.Result
	if r == nil {
		return l.text("尚无压缩成品", "No compressed result yet")
	}
	text := l.importRoute(r.Mode, v.Model, r.Reason)
	if v.Mode == "model" && r.Mode == "local" {
		if r.Attempted {
			text += l.text("，已调用模型后回退", ", fell back after model call")
		} else {
			text += l.text("，未调用模型", ", no model call")
		}
	}
	return fmt.Sprintf(l.text("压缩完成 · %s · 成品 %d 字节", "Compressed · %s · %d bytes"), text, r.Bytes)
}

func (m *coreModel) reportImport(p *coreHandoffInfo) {
	v := p.record.Import
	outcome := m.handoffOutcomes[p.turn.RunParams]
	text := m.ui().importResult(v)
	if v.Result != nil {
		outcome.product = new(*v.Result)
	}
	if p.record.State == localipc.HandoffUnconfirmed {
		if unsentHandoff(outcome.reason) {
			if p.record.Reason == "handoff_context_overflow" {
				text += " · " + m.ui().sharedReason(p.record.Reason)
			}
			text += m.ui().text(" · 目标未收到，请重新预览并确认", " · Not delivered. Preview and confirm again.")
			if v.Result == nil && v.Mode == "model" {
				text += m.ui().text(" · 压缩模型可能已调用并计费", " · Compression model may have been called and billed")
			}
		} else {
			text += m.ui().text(" · 交接投递未确认，勿重发或改投", " · Delivery unconfirmed. Do not resend or redirect.")
		}
	}
	outcome.summary = text
	m.handoffOutcomes[p.turn.RunParams] = outcome
}
