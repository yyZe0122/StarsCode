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

func importReason(reason string) string {
	switch reason {
	case "empty":
		return "没有可压缩资料"
	case "unavailable":
		return "压缩模型或调用预算不可用"
	case "failed":
		return "压缩模型调用失败"
	case "invalid":
		return "模型摘要不可用"
	case "overflow":
		return "压缩输入或摘要超出窗口"
	}
	return ""
}

func importRoute(mode, model, reason string) string {
	if mode == "model" {
		return "模型压缩 · " + model
	}
	if reason != "" {
		return "本地精简 · " + importReason(reason)
	}
	return "本地精简"
}

func importResult(v *localipc.HandoffImport) string {
	r := v.Result
	if r == nil {
		return "尚无压缩成品"
	}
	text := importRoute(r.Mode, v.Model, r.Reason)
	if v.Mode == "model" && r.Mode == "local" {
		if r.Attempted {
			text += "，已调用模型后回退"
		} else {
			text += "，未调用模型"
		}
	}
	return fmt.Sprintf("压缩完成 · %s · 成品 %d 字节", text, r.Bytes)
}

func (m *coreModel) reportImport(p *coreHandoffInfo) {
	v := p.record.Import
	outcome := m.handoffOutcomes[p.turn.RunParams]
	text := importResult(v)
	if v.Result != nil {
		outcome.product = new(*v.Result)
	}
	if p.record.State == localipc.HandoffUnconfirmed {
		if unsentHandoff(outcome.reason) {
			if p.record.Reason == "handoff_context_overflow" {
				text += " · " + sharedReason(p.record.Reason)
			}
			text += " · 目标未收到，请重新预览并确认"
			if v.Result == nil && v.Mode == "model" {
				text += " · 压缩模型可能已调用并计费"
			}
		} else {
			text += " · 交接投递未确认，勿重发或改投"
		}
	}
	outcome.summary = text
	m.handoffOutcomes[p.turn.RunParams] = outcome
}
