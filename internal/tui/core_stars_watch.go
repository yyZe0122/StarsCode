package tui

import (
	"context"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// A watch and its channel pair belong to one visit, even when a user
// switches away and back to the same workspace and tree.
type starsWatch struct {
	ctx     context.Context
	stop    context.CancelFunc
	client  *coreclient.Client
	row     localipc.WorkflowSessionSummary
	events  chan starsWatchMsg
	applied chan struct{}

	loading       bool
	shortcut      *coreInteractionKey
	snapshot      coreclient.WorkflowSnapshot
	focus, scroll int
	detail        bool
	changed       map[string]bool
	changedEdges  map[string]bool
	inspect       *starInspector
}

type starsWatchMsg struct {
	watch    *starsWatch
	snapshot coreclient.WorkflowSnapshot
	err      error
}

func (m *coreModel) openStarsTask(row localipc.WorkflowSessionSummary) tea.Cmd {
	s := &m.stars
	previous := s.watch
	s.leave()
	m.motion.openPanel()
	m.motion.starFrames = 0
	ctx, stop := context.WithCancel(m.ctx)
	w := &starsWatch{
		ctx: ctx, client: m.client, row: row,
		events: make(chan starsWatchMsg), applied: make(chan struct{}, 1),
	}
	w.stop = func() {
		w.clearInspect("")
		stop()
	}
	if previous != nil && previous.row.TreeID == row.TreeID && previous.row.Workspace == row.Workspace {
		w.focus, w.detail, w.scroll = previous.focus, previous.detail, previous.scroll
	}
	s.watch = w
	if !m.client.Negotiated().Allows(localipc.WorkflowView) {
		s.problem = starsUnavailable
		return nil
	}
	if m.client.Disconnected() {
		return m.reconnectStars()
	}
	w.loading = true
	go w.follow()
	return w.next
}

func (w *starsWatch) follow() {
	err := w.client.WatchWorkflow(w.ctx, w.row.Workspace, w.row.TreeID, func(v coreclient.WorkflowSnapshot) error {
		select {
		case w.events <- starsWatchMsg{watch: w, snapshot: v}:
		case <-w.ctx.Done():
			return w.ctx.Err()
		}
		// Do not advance the client's recovery cursor before Update commits.
		select {
		case <-w.applied:
			return nil
		case <-w.ctx.Done():
			return w.ctx.Err()
		}
	})
	select {
	case w.events <- starsWatchMsg{watch: w, err: err}:
	case <-w.ctx.Done():
	}
}

func (w *starsWatch) next() tea.Msg {
	// WatchWorkflow may redial privately. A blank Agent has no tree
	// subscription to signal loss of the *main* command connection.
	for {
		select {
		case msg := <-w.events:
			return msg
		case <-w.ctx.Done():
			return nil
		case <-time.After(time.Second):
			if w.client.Disconnected() {
				return starsWatchMsg{watch: w, err: context.Canceled}
			}
		}
	}
}

func (m *coreModel) receiveStarsWatch(msg starsWatchMsg) tea.Cmd {
	s, w, v := &m.stars, msg.watch, msg.snapshot
	if !s.open || w != s.watch || w.client != m.client {
		return nil
	}
	w.loading = false
	if m.client.Disconnected() || msg.err != nil || !w.valid(v) {
		w.stop()
		w.snapshot = coreclient.WorkflowSnapshot{}
		if m.client.Disconnected() {
			return m.reconnectStars()
		}
		s.problem = "执行图已失效，按 R 重新读取"
		return nil
	}
	graph := v.Items["graph"].Graph
	w.focus = min(w.focus, len(graph.Nodes)-1)
	w.clearInspect("执行图已更新，按 R 重读详情")
	m.markStarChanges(w, v)
	w.snapshot = v
	w.applied <- struct{}{}
	if target := w.shortcut; target != nil {
		w.shortcut = nil
		return tea.Batch(w.next, m.followAgentStarControl(*target))
	}
	return w.next
}

func (w *starsWatch) valid(v coreclient.WorkflowSnapshot) bool {
	graph := v.Items["graph"].Graph
	if v.InstanceID != w.client.Negotiated().InstanceID || v.TreeID != w.row.TreeID ||
		v.HeadSeq < w.row.HeadSeq || v.StateSeq < w.snapshot.StateSeq ||
		graph == nil || len(graph.Nodes) == 0 || v.Items["state"].State == nil {
		return false
	}
	if id := v.Items["state"].State.InFlight; id != "" && v.Items["node/"+id].Node == nil {
		return false
	}
	for _, n := range graph.Nodes {
		if node := v.Items["node/"+n.NodeID].Node; node == nil || node.NodeID != n.NodeID {
			return false
		}
	}
	for _, e := range graph.Edges {
		if edge := v.Items["edge/"+e.EdgeID].Edge; edge == nil || edge.EdgeID != e.EdgeID {
			return false
		}
	}
	return true
}

func (m *coreModel) starsGraphCurrent() bool {
	s, w := &m.stars, m.stars.watch
	return s.open && w != nil && w.client == m.client && !m.client.Disconnected() &&
		w.ctx.Err() == nil && w.snapshot.Items != nil && s.problem == "" &&
		(m.root.TreeID != w.row.TreeID || m.root.StartSeq <= w.snapshot.HeadSeq)
}

// Actions must still send the captured state sequence and pending identity
// to Core. A list row is metadata only, never evidence of a current decision.
func (m *coreModel) starsTask() (localipc.WorkflowSessionSummary, coreclient.WorkflowSnapshot, *localipc.WorkflowNode, bool) {
	s, w := &m.stars, m.stars.watch
	if !m.starsGraphCurrent() || s.locked(w.row.TreeID) || m.agentControlInFlight(w.row.TreeID) {
		return localipc.WorkflowSessionSummary{}, coreclient.WorkflowSnapshot{}, nil, false
	}
	node := w.snapshot.Items["graph"].Graph.Nodes[w.focus]
	return w.row, w.snapshot, w.snapshot.Items["node/"+node.NodeID].Node, true
}

func (m *coreModel) backToStarsList() tea.Cmd {
	s := &m.stars
	s.selected = s.watch.row.TreeID
	// A workflow can finish while its graph is open. Entering directly
	// from the Agent also has no list category to return to.
	if state := s.watch.snapshot.Items["state"].State; state != nil {
		switch {
		case s.watch.row.ArchivedAt != "":
			s.view, s.todo = 2, false
		case state.Completed || state.Terminated:
			s.view, s.todo = 1, false
		default:
			s.view = 0
		}
	}
	s.leave()
	m.motion.openPanel()
	return m.loadStarsList(false)
}

func (m *coreModel) starsGraphKey(key string) tea.Cmd {
	w := m.stars.watch
	if w.inspect != nil {
		return m.starInspectKey(key)
	}
	switch key {
	case "a", "A", "m", "M", "f6":
		return m.openStarControl(key)
	case "h", "H", "b", "B", "d", "D", "u", "U":
		return m.openStarInspect(key)
	case "esc", "left":
		if w.detail {
			w.detail, w.scroll = false, 0
			return nil
		}
		return m.backToStarsList()
	case "r", "R":
		return m.openStarsTask(w.row)
	}
	if w.snapshot.Items == nil {
		return nil
	}
	nodes := w.snapshot.Items["graph"].Graph.Nodes
	switch key {
	case "enter", "right":
		if key == "enter" && w.snapshot.Items["pending"].Pending != nil {
			return m.openStarControl(key)
		}
		w.detail, w.scroll = true, 0
	case "tab", "shift+tab":
		step := 1
		if key == "shift+tab" {
			step = -1
		}
		w.focus, w.scroll = (w.focus+step+len(nodes))%len(nodes), 0
	case "n", "N":
		if p := w.snapshot.Items["pending"].Pending; p != nil && p.NodeID != "" {
			for i, n := range nodes {
				if n.NodeID == p.NodeID {
					w.focus, w.scroll = i, 0
					return nil
				}
			}
		}
		for i := 1; i <= len(nodes); i++ {
			next := (w.focus + i) % len(nodes)
			node := w.snapshot.Items["node/"+nodes[next].NodeID].Node
			if node.Status == workflow.NodeWaiting {
				w.focus, w.scroll = next, 0
				break
			}
		}
	default:
		if w.detail {
			last := max(0, len(m.starsNodeLines())-m.starsPage())
			w.scroll = starsMove(key, min(w.scroll, last), last+1, m.starsPage())
		} else {
			w.focus = starsMove(key, w.focus, len(nodes), m.starsPage())
		}
	}
	return nil
}

func starsGraphStatus(v coreclient.WorkflowSnapshot) string {
	st := v.Items["state"].State
	switch {
	case st.Completed:
		return "已完成" + starAcceptanceStatus(st.Acceptance)
	case st.Terminated:
		return "已终止"
	case v.Items["pending"].Pending != nil:
		return starsStatus(v.Items["pending"].Pending.Kind)
	case st.CompleteRequested:
		return "正在汇总"
	case slices.ContainsFunc(v.Items["graph"].Graph.Nodes, func(n workflow.Node) bool {
		node := v.Items["node/"+n.NodeID].Node
		return node.Status == workflow.NodeWaiting && node.InteractionID != ""
	}):
		return "待审批"
	case st.InFlight != "" && v.Items["node/"+st.InFlight].Node.Status == workflow.NodeWaiting:
		return "等待中"
	case st.RunID != "":
		return "运行中"
	default:
		return "待续轮"
	}
}
