package tui

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// The owner retains the panel (even when hidden) while locked. Deliver its
// messages to update and use resume to reopen it, never recreate a pending edit.
type starGraph struct {
	client                   *coreclient.Client
	gen                      uint64
	workspace, hostWorkspace string
	base                     *localipc.WorkflowGetResult
	starGraphDraft
	undo                    []starGraphDraft
	page, notice, confirm   string
	armed, closed, conflict bool
	focus, scroll           int
	form                    *graphForm
	roles                   []localipc.ProfileSummary
	models                  []string
	role                    *starGraphRoleRequest
	job                     *graphJob
	edit                    *coreclient.WorkflowEdit
	submitted               workflow.WorkflowV1
	saved                   *localipc.WorkflowWriteReceipt
	details                 []string
}

type starGraphDraft struct {
	scope  driver.Scope
	graph  workflow.WorkflowV1
	cursor int
}

func newStarGraph(m *coreModel, workspace string, scope driver.Scope, source *localipc.WorkflowGetResult, basic bool) *starGraph {
	p := &starGraph{client: m.client, gen: m.gen, workspace: workspace, hostWorkspace: m.cfg.Workspace}
	if scope == "" {
		scope = driver.GlobalScope
	}
	p.scope = scope
	if source != nil {
		physical := *source
		physical.Workflow = cloneStarGraph(source.Workflow)
		p.base, p.scope, p.graph = &physical, source.Scope, cloneStarGraph(source.Workflow)
		if d := source.Diagnostic; d != nil {
			p.locate(d)
		}
		return p
	}
	p.graph = workflow.WorkflowV1{
		SchemaVersion: 1, WorkflowID: "新星链", DisplayName: "新星链", State: workflow.Active,
		Nodes: []workflow.Node{}, Edges: []workflow.Edge{}, TerminalIDs: []string{},
		Limits: workflow.Limits{DefaultNodeRetries: 2, MaxReworksPerEdge: 4, MaxTotalAttempts: 128},
	}
	if basic {
		p.graph.Nodes = []workflow.Node{{NodeID: "star", Kind: workflow.Star}, {NodeID: "planet", Kind: workflow.Planet}}
		p.graph.TerminalIDs = []string{"planet"}
		p.notice = graphSummary(&p.graph, 0, 1)
	}
	return p
}

func cloneStarGraph(w workflow.WorkflowV1) workflow.WorkflowV1 {
	w.Nodes = slices.Clone(w.Nodes)
	for i := range w.Nodes {
		n := &w.Nodes[i]
		n.Inputs, n.Outputs = slices.Clone(n.Inputs), slices.Clone(n.Outputs)
		if n.ProfileRef != nil {
			n.ProfileRef = new(*n.ProfileRef)
		}
		if n.Layout != nil {
			n.Layout = new(*n.Layout)
		}
		if n.MaxRetries != nil {
			n.MaxRetries = new(*n.MaxRetries)
		}
		if n.Required != nil {
			n.Required = new(*n.Required)
		}
	}
	w.Edges, w.TerminalIDs = slices.Clone(w.Edges), slices.Clone(w.TerminalIDs)
	return w
}

func (p *starGraph) dirty() bool {
	return p.base == nil || !reflect.DeepEqual(p.graph, p.base.Workflow)
}

func (p *starGraph) size() int {
	return len(p.graph.Nodes) + len(p.graph.Edges) + len(p.graph.TerminalIDs)
}

func (p *starGraph) nodeSelected() bool {
	return p.cursor < len(p.graph.Nodes)
}

func (p *starGraph) root() {
	p.page, p.confirm, p.armed, p.form, p.focus, p.scroll = "", "", false, nil, 0, 0
	p.roles, p.models, p.details = nil, nil, nil
}

// Mutations work on detached drafts. Rejecting an edit cannot leave a
// half-added port, a dangling rename, or an undo record for a failed action.
func (p *starGraph) change(next workflow.WorkflowV1, scope driver.Scope, cursor int) string {
	if _, err := next.Ref(scope); err != nil {
		return graphIssue(err)
	}
	p.root()
	if p.scope != scope || !reflect.DeepEqual(next, p.graph) {
		if len(p.undo) == 16 {
			p.undo = slices.Delete(p.undo, 0, 1)
		}
		p.undo = append(p.undo, p.starGraphDraft)
		p.graph, p.scope = next, scope
		p.notice = "草稿已改 · Ctrl+Z 撤销 · Ctrl+S 保存"
	}
	p.cursor = max(0, min(cursor, p.size()-1))
	return ""
}

func (p *starGraph) remove() {
	w := cloneStarGraph(p.graph)
	i := p.cursor
	switch {
	case p.page == "ports":
		n := &w.Nodes[i]
		if graphNodeIndex(w, n.NodeID) != i {
			p.notice = "请先修正重复节点 ID"
			return
		}
		port, out := graphPort(*n, p.focus)
		ports := &n.Inputs
		at := p.focus
		if out {
			ports, at = &n.Outputs, at-len(n.Inputs)
		}
		*ports = slices.Delete(*ports, at, at+1)
		if !slices.ContainsFunc(*ports, func(v workflow.Port) bool { return v.PortID == port.PortID }) {
			w.Edges = slices.DeleteFunc(w.Edges, func(e workflow.Edge) bool {
				return out && e.From == n.NodeID && e.OutputPort == port.PortID ||
					!out && e.To == n.NodeID && e.InputPort == port.PortID
			})
		}
	case i < len(w.Nodes):
		id := w.Nodes[i].NodeID
		w.Nodes = slices.Delete(w.Nodes, i, i+1)
		if graphNodeIndex(w, id) == -1 {
			w.Edges = slices.DeleteFunc(w.Edges, func(e workflow.Edge) bool { return e.From == id || e.To == id })
			w.TerminalIDs = slices.DeleteFunc(w.TerminalIDs, func(t string) bool { return t == id })
		}
	case i < len(w.Nodes)+len(w.Edges):
		j := i - len(w.Nodes)
		w.Edges = slices.Delete(w.Edges, j, j+1)
	default:
		j := i - len(w.Nodes) - len(w.Edges)
		w.TerminalIDs = slices.Delete(w.TerminalIDs, j, j+1)
	}
	p.apply(w, i)
}

func (p *starGraph) apply(w workflow.WorkflowV1, cursor int) {
	if note := p.change(w, p.scope, cursor); note != "" {
		p.notice = note
	}
}

func (p *starGraph) terminal() {
	if p.cursor >= len(p.graph.Nodes)+len(p.graph.Edges) && p.cursor < p.size() {
		p.remove()
		return
	}
	if !p.nodeSelected() || p.graph.Nodes[p.cursor].Kind == workflow.Star {
		p.notice = "请先选中行星或人工门"
		return
	}
	w := cloneStarGraph(p.graph)
	id := w.Nodes[p.cursor].NodeID
	if graphNodeIndex(w, id) != p.cursor {
		p.notice = "节点 ID 重复，请先改名"
		return
	}
	if idx := slices.Index(w.TerminalIDs, id); idx >= 0 {
		w.TerminalIDs = slices.Delete(w.TerminalIDs, idx, idx+1)
	} else {
		w.TerminalIDs = append(w.TerminalIDs, id)
	}
	p.apply(w, p.cursor)
}

func graphPort(n workflow.Node, i int) (workflow.Port, bool) {
	if i < len(n.Inputs) {
		return n.Inputs[i], false
	}
	return n.Outputs[i-len(n.Inputs)], true
}

// -2 marks an ambiguous ID. Index-based edits remain available for repair.
func graphNodeIndex(w workflow.WorkflowV1, id string) int {
	index := -1
	for i, n := range w.Nodes {
		if n.NodeID == id {
			if index >= 0 {
				return -2
			}
			index = i
		}
	}
	return index
}

func graphNextID(prefix string, used func(string) bool) string {
	for i := 1; ; i++ {
		id := prefix + strconv.Itoa(i)
		if !used(id) {
			return id
		}
	}
}

func graphEdgeID(w workflow.WorkflowV1) string {
	return graphNextID("edge", func(id string) bool {
		return slices.ContainsFunc(w.Edges, func(e workflow.Edge) bool { return e.EdgeID == id })
	})
}

func graphSummary(w *workflow.WorkflowV1, from, to int) string {
	a, b := &w.Nodes[from], &w.Nodes[to]
	if a.Kind != workflow.Star || b.Kind != workflow.Planet {
		return "摘要委派须从恒星连到行星"
	}
	const id = "task_summary"
	port := workflow.Port{PortID: id, TypeID: id, Modality: "text"}
	exists := func(ports []workflow.Port) (bool, bool) {
		seen := false
		for _, v := range ports {
			if v.PortID != id {
				continue
			}
			if seen || v != port {
				return false, false
			}
			seen = true
		}
		return seen, true
	}
	out, ok := exists(a.Outputs)
	in, match := exists(b.Inputs)
	if !ok || !match {
		return "task_summary 同名端口重复或类型冲突"
	}
	var delegated, linked bool
	for _, e := range w.Edges {
		if e.To != b.NodeID {
			continue
		}
		if e.Kind == workflow.Delegate {
			if delegated || e.From != a.NodeID {
				return "委派冲突，请先修正已有连线"
			}
			delegated = true
		}
		if e.Kind == workflow.Artifact && e.InputPort == id {
			if linked || e.From != a.NodeID || e.OutputPort != id {
				return "task_summary 输入已被占用"
			}
			linked = true
		}
	}
	total := len(w.Edges)
	if !delegated {
		total++
	}
	if !linked {
		total++
	}
	if total > 256 {
		return "连线总数不能超过 256"
	}
	if !out {
		a.Outputs = append(a.Outputs, port)
	}
	if !in {
		b.Inputs = append(b.Inputs, port)
	}
	if !delegated {
		w.Edges = append(w.Edges, workflow.Edge{EdgeID: graphEdgeID(*w), Kind: workflow.Delegate, From: a.NodeID, To: b.NodeID})
	}
	if !linked {
		w.Edges = append(w.Edges, workflow.Edge{EdgeID: graphEdgeID(*w), Kind: workflow.Artifact, From: a.NodeID, To: b.NodeID, OutputPort: id, InputPort: id})
	}
	return ""
}

func graphIssue(err error) string {
	d, ok := errors.AsType[*workflow.ValidationError](err)
	if !ok {
		return "图声明无效"
	}
	where := ""
	if d.NodeID != "" {
		where = "节点 " + d.NodeID + " · "
	}
	if d.EdgeID != "" {
		where = "连线 " + d.EdgeID + " · "
	}
	return fmt.Sprintf("%s%s · %s", where, d.Field, d.Reason)
}

func (p *starGraph) locate(err error) {
	p.root()
	p.notice = graphIssue(err)
	d, ok := errors.AsType[*workflow.ValidationError](err)
	if !ok {
		return
	}
	if d.NodeID != "" {
		if i := graphNodeIndex(p.graph, d.NodeID); i >= 0 {
			p.cursor = i
			return
		}
	} else if d.EdgeID != "" {
		found := -1
		for i, e := range p.graph.Edges {
			if e.EdgeID == d.EdgeID {
				if found >= 0 {
					found = -2
					break
				}
				found = i
			}
		}
		if found >= 0 {
			p.cursor = len(p.graph.Nodes) + found
			return
		}
	} else {
		return
	}
	p.notice += " · 引用缺失或重复，请按行核对"
}
