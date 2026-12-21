package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func rootCandidateText(n *localipc.CandidateNotice, seq int64) string {
	if n == nil {
		return ""
	}
	label := fmt.Sprintf("主任务 · 轮次起始 #%d", n.AdmissionSeq)
	if seq != n.AdmissionSeq && n.Steps[len(n.Steps)-1].Reason == "selected" {
		label += fmt.Sprintf(" · 尝试起始 #%d", seq)
	}
	return label + " · " + CandidateText(n)
}

// CandidateText renders one committed decision, not the entire earlier
// history carried in its prefix. Both terminals use the same plain text.
func CandidateText(n *localipc.CandidateNotice) string {
	if n == nil {
		return ""
	}
	first := len(n.Steps) - 1
	for first > 0 && !n.Steps[first].Rejected() {
		first--
	}
	var text strings.Builder
	switch {
	case n.Steps[len(n.Steps)-1].Reason != "selected":
		text.WriteString("角色候选已耗尽 (profile_candidates_exhausted)")
	case n.Steps[first].Rejected():
		text.WriteString("角色候选切换")
	default:
		text.WriteString("角色初选")
	}
	for i := first; i < len(n.Steps); i++ {
		s := n.Steps[i]
		effort := s.Effort
		if effort == "" {
			effort = "不传"
		}
		fmt.Fprintf(&text, "\n候选 #%d %s %s · 强度 %s · ", i+1, s.Driver, s.Model, effort)
		switch s.Reason {
		case "selected":
			if n.Steps[first].Rejected() {
				text.WriteString("改用")
			} else {
				text.WriteString("选用")
			}
		case "rate_limited":
			text.WriteString("限流 (rate_limited)")
		case "insufficient_quota":
			text.WriteString("配额不足 (insufficient_quota)")
		case "instance_missing":
			text.WriteString("跳过，实例缺失 (instance_missing)")
		case "model_missing":
			text.WriteString("跳过，模型缺失 (model_missing)")
		case "credential_missing":
			text.WriteString("跳过，凭据缺失 (credential_missing)")
		case "executable_missing":
			text.WriteString("跳过，程序缺失 (executable_missing)")
		case "duplicate":
			fmt.Fprintf(&text, "跳过，与候选 #%d 重复 (duplicate)", s.DuplicateOf)
		}
	}
	return text.String()
}

// A replacement connection can have fewer permissions even in the same
// instance. Remove only candidate data, including cached rendered lines.
func (m *coreModel) dropCandidateNotices() {
	m.tasks.candidates, m.tasks.candidateOffset = nil, 0
	for i := range m.history.pages {
		page := &m.history.pages[i]
		for j := range page.Records {
			page.Records[j].Candidate = nil
		}
		page.Records = slices.DeleteFunc(page.Records, func(r localipc.RootHistoryRecord) bool {
			return r.Type == localipc.CandidateSwitched
		})
	}
	m.history.output = coreOutputSection{}
	m.projectHistory()
	o := &m.output
	for i := range o.blocks {
		b := &o.blocks[i]
		if b.candidate != "" {
			o.bytes -= len(b.candidate)
			b.candidate, b.width = "", 0
			b.layout(m.width, &m.paintStats)
		}
	}
	o.blocks = slices.DeleteFunc(o.blocks, func(b coreOutputBlock) bool { return b.kind == localipc.CandidateSwitched })
	o.indexFrom(0)
	m.syncOutputSeam()
	m.refresh(false)
}
