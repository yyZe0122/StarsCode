package tui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// A smaller grant may remove the graph, but cannot release an earlier write.
func (m *coreModel) agentStarControls() bool {
	return m.root.TreeKind == localipc.TreeKindWorkflow && (m.client.Negotiated().Allows(localipc.WorkflowView) ||
		m.stars.controls.find(m.root.TreeID) != nil || m.stars.locked(m.root.TreeID))
}

// Only an explicit key opens Stars. Pin the visible item before the first
// graph read. An empty item means a request to review cancelling this run.
func (m *coreModel) openAgentStarControl(interaction bool) tea.Cmd {
	s := &m.stars
	if w := s.controls.find(m.root.TreeID); w != nil {
		cmd := m.openStars()
		m.openControlReceipt(w)
		return cmd
	}
	if s.locked(m.root.TreeID) {
		m.selectionNotice("任务有写入待核实，请在群星任务列表按 U 查看")
		return nil
	}
	target := coreInteractionKey{turn: m.turnView()}
	if interaction {
		q := &m.interactions
		if len(q.cards) == 0 {
			m.selectionNotice("暂无待处理项")
			return nil
		}
		target = q.cards[q.focus].key
	}
	cmd := m.openStars()
	if s.watch.loading {
		s.watch.shortcut = &target
	}
	return cmd
}

func (p *starControl) currentAgentTurn(m *coreModel) bool {
	return m.phase == coreReady && m.root.State == "running" && m.root.TreeKind == localipc.TreeKindWorkflow &&
		m.turnView() == p.agentTurn && m.cfg.Workspace == p.row.Workspace && m.root.StartSeq == p.star().AdmissionSeq &&
		p.active() && p.runID() == p.agentTurn.RunID && !m.cancelSent &&
		(p.card == nil || slices.Contains(m.root.Pending, p.card.key.Pending))
}

func (m *coreModel) followAgentStarControl(target coreInteractionKey) tea.Cmd {
	m.openStarControl("m")
	p := m.stars.controls.panel
	if p == nil || p.receipt != nil {
		return nil
	}
	p.agentTurn = target.turn
	if !p.currentAgentTurn(m) {
		p.show("expired")
		return nil
	}
	for _, option := range p.options(m) {
		if target.ID == "" && option.op == "cancel_run" {
			return p.activate(m, option)
		}
		if target.ID != "" && option.op == "interact" && slices.Contains(m.root.Pending, target.Pending) {
			p.show("interaction")
			p.pending = slices.Clone(m.root.Pending)
			return p.fetchCard(&target.Pending)
		}
	}
	p.show("expired")
	return nil
}
