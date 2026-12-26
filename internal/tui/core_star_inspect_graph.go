package tui

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func starAcceptanceStatus(a *localipc.WorkflowAcceptance) string {
	switch {
	case a == nil:
		return ""
	case a.Failed > 0:
		return " · 验收未通过"
	case a.Unverified > 0 || a.AcceptedGaps:
		return " · 有待验证"
	case a.Verified > 0:
		return " · 已核实"
	default:
		return ""
	}
}

func starAcceptanceLines(st *localipc.WorkflowState) []string {
	var lines []string
	if st.StrictAcceptance {
		lines = append(lines, "已开启严格验收")
	}
	if a := st.Acceptance; a != nil {
		lines = append(lines, fmt.Sprintf("验收 · 未通过 %d · 待验证 %d · 已核实 %d", a.Failed, a.Unverified, a.Verified))
		if a.AcceptedGaps {
			lines = append(lines, "已接受缺口，保留原验收结论")
		}
		lines = append(lines, "B → 进度 查看逐项依据")
	}
	return lines
}

func starDeclaration(g *workflow.ExecutionGraph, n workflow.Node) []string {
	lines := []string{"冻结的节点声明"}
	if ref := n.ProfileRef; ref != nil {
		p := g.Profile(n.NodeID)
		mode := string(p.Mode)
		if p.Mode == driver.Plan {
			mode = "plan（只读）"
		}
		lines = append(lines, starScope(ref.Scope)+" · "+ref.ProfileID+" @"+ref.Revision,
			p.Role+" · "+mode+" · "+starWorktree(p.Worktree), "权限上限 · "+coreEffects(p.PermissionCeiling))
		if n.Model != "" {
			lines = append(lines, "预设模型 "+n.Model+" · 实际调用见 U")
		}
	}
	for _, port := range n.Inputs {
		lines = append(lines, "输入端口 "+graphPortText(port))
	}
	for _, port := range n.Outputs {
		lines = append(lines, "输出端口 "+graphPortText(port))
	}
	return lines
}

func starPrerequisite(v coreclient.WorkflowSnapshot, e workflow.Edge) string {
	src := v.Items["node/"+e.From].Node
	if !src.Valid {
		return " · 前置未满足"
	}
	if e.Kind == workflow.Artifact {
		if !slices.ContainsFunc(src.Outputs, func(o workflow.Output) bool { return o.PortID == e.OutputPort }) {
			return " · 尚未发布"
		}
		return fmt.Sprintf(" · 当前产物 #%d", src.OutputAttemptNo)
	}
	return " · 前置有效"
}

func starVersionLines(v coreclient.WorkflowSnapshot, n *localipc.WorkflowNode) []string {
	var lines []string
	for _, in := range n.Inputs {
		src := v.Items["node/"+in.NodeID].Node
		status := "来源版本已失效"
		if src != nil && src.Valid && src.OutputAttemptNo == in.AttemptNo && slices.Contains(src.Outputs, workflow.Output{
			PortID: in.OutputPort, TypeID: in.TypeID, Modality: in.Modality, SHA256: in.SHA256, Bytes: in.Bytes,
		}) {
			status = "来源有效"
		}
		lines = append(lines, fmt.Sprintf("输入 %s ← %s.%s · 尝试 #%d · %s", in.InputPort, in.NodeID, in.OutputPort, in.AttemptNo, status),
			fmt.Sprintf("%s · %s · %d 字节 · SHA-256 %s", in.TypeID, in.Modality, in.Bytes, in.SHA256))
	}
	for _, o := range n.Outputs {
		status := "不可用"
		if n.Valid {
			status = "有效"
		} else if n.Status == workflow.NodeInvalidated {
			status = "已失效"
		}
		lines = append(lines, fmt.Sprintf("输出 %s.%s · 发布尝试 #%d · %s", n.NodeID, o.PortID, n.OutputAttemptNo, status),
			fmt.Sprintf("%s · %s · %d 字节 · SHA-256 %s", o.TypeID, o.Modality, o.Bytes, o.SHA256))
	}
	return lines
}

// A supervising star stays open while a planet is working. Only the
// execution identified by the current graph deserves a moving marker.
func starRunningNode(v coreclient.WorkflowSnapshot) string {
	st := v.Items["state"].State
	if st.RunID == "" || st.Completed || st.Terminated || v.Items["pending"].Pending != nil {
		return ""
	}
	id := st.InFlight
	if id == "" {
		id = v.Items["graph"].Graph.StarID()
	}
	n := v.Items["node/"+id].Node
	if n != nil && n.Status == workflow.NodeRunning && !n.CancelRequested && n.RunID == st.RunID {
		return id
	}
	return ""
}

func starExecutionState(v coreclient.WorkflowSnapshot, n workflow.Node) string {
	node := v.Items["node/"+n.NodeID].Node
	if node.Status == workflow.NodeRunning && !node.CancelRequested {
		if v.Items["pending"].Pending != nil {
			return "待核实"
		}
		if n.Kind == workflow.Star && v.Items["state"].State.InFlight != "" {
			return "等待节点"
		}
	}
	return starsNodeState(node)
}

func (m *coreModel) starActivityVisible() bool {
	s, w := &m.stars, m.stars.watch
	if !m.starsGraphCurrent() || s.help || s.controls.panel != nil || s.chains.panel != nil || m.starProfiles.panel != nil || s.receipt != nil || s.confirm != nil || m.height < 3 {
		return false
	}
	if w.inspect != nil {
		return w.inspect.stop != nil
	}
	if w.detail {
		return false
	}
	id := starRunningNode(w.snapshot)
	nodes := w.snapshot.Items["graph"].Graph.Nodes
	page := m.starsPage()
	start := max(0, min(w.focus-page/2, len(nodes)-page))
	return id != "" && slices.ContainsFunc(nodes[start:min(start+page, len(nodes))], func(n workflow.Node) bool { return n.NodeID == id })
}

func (m *coreModel) markStarChanges(w *starsWatch, v coreclient.WorkflowSnapshot) {
	m.motion.starFrames = 0
	w.changed, w.changedEdges = nil, nil
	old := w.snapshot
	if !m.motion.enabled || old.Items == nil {
		return
	}
	g := v.Items["graph"].Graph
	w.changed = make(map[string]bool)
	w.changedEdges = make(map[string]bool)
	for _, n := range g.Nodes {
		key := "node/" + n.NodeID
		if !reflect.DeepEqual(old.Items[key].Node, v.Items[key].Node) {
			w.changed[n.NodeID] = true
		}
	}
	for _, e := range g.Edges {
		key := "edge/" + e.EdgeID
		changed := !reflect.DeepEqual(old.Items[key].Edge, v.Items[key].Edge)
		if e.Kind == workflow.Artifact {
			a, b := old.Items["node/"+e.From].Node, v.Items["node/"+e.From].Node
			changed = changed || a == nil || a.Valid != b.Valid || a.OutputAttemptNo != b.OutputAttemptNo || !slices.Equal(a.Outputs, b.Outputs)
		}
		if changed {
			w.changedEdges[e.EdgeID] = true
		}
	}
	if len(w.changed)+len(w.changedEdges) > 0 {
		m.motion.starFrames = coreChangeFrames
	}
}

func (m *coreModel) starNodeStyle(n *localipc.WorkflowNode, text string, focused, routeChanged bool) string {
	if m.motion.plain {
		return text
	}
	if m.motion.starFrames > 0 && (m.stars.watch.changed[n.NodeID] || routeChanged) {
		return accent.Bold(m.motion.starFrames > 1).Underline(true).Render(text)
	}
	if focused {
		return text
	}
	switch n.Status {
	case workflow.NodeFailed:
		return danger.Render(text)
	case workflow.NodeWaiting, workflow.ChangesRequested:
		return caution.Render(text)
	case workflow.NodeInvalidated:
		return muted.Render(text)
	}
	if n.Ready {
		return positive.Render(text)
	}
	return text
}
