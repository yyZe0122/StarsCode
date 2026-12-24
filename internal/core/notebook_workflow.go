package core

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type notebookWorkflow struct {
	workflowAcceptancePage
	StateSeq          int64          `json:"state_seq,string"`
	NextAction        string         `json:"next_action"`
	Blocked           string         `json:"blocked,omitempty"`
	CompleteRequested bool           `json:"complete_requested,omitempty"`
	Completed         bool           `json:"completed,omitempty"`
	Terminated        bool           `json:"terminated,omitempty"`
	RemainingAttempts int            `json:"remaining_attempts"`
	UnmetCount        int            `json:"unmet_count"`
	RemainingReworks  map[string]int `json:"remaining_reworks,omitempty"`
	Nodes             []notebookNode `json:"nodes,omitempty"`
}

type notebookNode struct {
	workflowPageNode
	Ready            bool           `json:"ready,omitempty"`
	Unmet            bool           `json:"unmet,omitempty"`
	RemainingRetries *int           `json:"remaining_retries,omitempty"`
	OutputAttemptNo  int            `json:"output_attempt_no,omitempty"`
	Outputs          []notebookPort `json:"outputs,omitempty"`
	seq              int64
}

type notebookPort struct {
	PortID   string `json:"port_id"`
	SHA256   string `json:"sha256"`
	Delivery string `json:"delivery"`
	Offset   int    `json:"offset,omitempty"`
}

// If the whole publication passed the delivery filter, its pages identify
// every readable port. Otherwise a sibling may still be readable on demand.
func (q notebookReader) notePlanetPorts(id string, report *workflowPageReport, pages []workflowArtifactPage) {
	if report == nil && len(pages) == 0 {
		return
	}
	seq := q.s.workflow.ResultSeq(id)
	for _, out := range q.s.workflow.Nodes[id].Outputs {
		q.visible[workflowArtifactKey{seq, out.PortID}] = false
	}
	for _, page := range pages {
		q.visible[workflowArtifactKey{seq, page.PortID}] = true
	}
}

// State pages and rebuilt context group ports by producer. Reuse the
// results already inspected for a step or progress and read pinned inputs
// just once for any remaining ports on the page.
type workflowPortReader struct {
	notebookReader
	access workflowAccess
	nodeID string
	body   workflowResultBody
}

func (q *workflowPortReader) describe(nodeID string, out workflow.Output) notebookPort {
	p := notebookPort{PortID: out.PortID, SHA256: out.SHA256, Delivery: "reference_only"}
	if !q.access.Task || !q.access.Notebook || !q.access.Recipient || out.Modality != agentprofile.Text {
		return p
	}
	if nodeID == q.s.workflow.Graph.StarID() {
		if isTaskSummary(out) && q.s.taskSummary != nil && q.s.taskSummary.source == "text" {
			if _, err := q.taskSummaryText(q.s.workflow.Nodes[nodeID].OutputAttemptNo, out.SHA256, true); err == nil {
				p.Delivery = "readable"
			}
		}
		return p
	}
	if !q.access.Reports {
		return p
	}
	key := workflowArtifactKey{q.s.workflow.ResultSeq(nodeID), out.PortID}
	if _, checked := q.visible[key]; !checked {
		if q.nodeID != nodeID {
			q.nodeID = nodeID
			// A missing or damaged result only withholds access to its body.
			q.body, _ = q.planetResult(q.s.workflow.Root, nodeID, "")
		}
		q.visible[key] = q.planetPortReadable(nodeID, out, q.body)
	}
	return q.notebookPort(nodeID, out)
}

func (q notebookReader) notebookPort(nodeID string, out workflow.Output) notebookPort {
	p := notebookPort{PortID: out.PortID, SHA256: out.SHA256, Delivery: "reference_only"}
	key := workflowArtifactKey{q.s.workflow.ResultSeq(nodeID), out.PortID}
	if !q.visible[key] {
		return p
	}
	p.Delivery = "readable"
	if q.s.workflowArtifactDelivered(nodeID, q.s.workflow.Nodes[nodeID].OutputAttemptNo, out.PortID, out.SHA256) {
		p.Delivery = "delivered"
	} else if p.Offset = q.s.notebook.artifacts[key]; p.Offset > 0 {
		p.Delivery = "partial"
	}
	return p
}

// Use the complete frontier for advice, then fit current versions in event
// order. Only the state tool supplies the full graph and action arguments.
func (q notebookReader) workflowSummary(limit int) (*notebookWorkflow, bool) {
	s, w := q.s, q.s.workflow
	a := w.Actions()
	guide := s.workflowOptions(a, nil)
	out := &notebookWorkflow{
		workflowAcceptancePage: s.acceptancePage(),
		StateSeq:               w.StateSeq, NextAction: guide.NextAction, CompleteRequested: w.CompleteRequested,
		Completed: w.Completed, Terminated: w.Terminated, RemainingAttempts: a.RemainingAttempts, UnmetCount: len(a.Unmet),
	}
	if d := cmp.Or(a.Blocked, w.NeedsDecision); d != nil {
		out.Blocked = d.Reason
	}
	base, _ := json.Marshal(out)
	shortened := false
	if len(base) > limit && len(out.Requirements) > 0 {
		out.Requirements, out.MoreRequirements, shortened = nil, true, true
		base, _ = json.Marshal(out)
	}
	if len(base) > limit {
		return nil, true
	}
	showFailure := s.canShowPlanetFailure(guide.Access)
	var nodes []notebookNode
	for _, node := range w.Graph.Nodes {
		id := node.NodeID
		n := w.Nodes[id]
		if node.Kind == workflow.Star && len(n.Outputs) == 0 || q.c.shouldWithholdInput(id) {
			continue
		}
		// A gate's admission belongs to the supervisor. Its interaction ID
		// is the committed request sequence, not the supervisor's start.
		gate, _ := strconv.ParseInt(n.InteractionID, 10, 64)
		item := notebookNode{
			workflowPageNode: workflowPageNode{NodeID: id, Kind: node.Kind, Status: n.Status, Valid: n.Valid,
				FindingFailed: s.workflowFindingFailed(id), ResultSeq: w.ResultSeq(id),
				AttemptNo: n.AttemptNo, AdmissionSeq: n.AdmissionSeq, Review: n.Review, ReviewSeq: n.ReviewSeq},
			Ready: slices.Contains(a.Ready, id), Unmet: slices.Contains(a.Unmet, id),
			seq: max(n.AdmissionSeq, gate, n.ReviewSeq, w.ResultSeq(id)),
		}
		if retries, ok := a.RemainingRetries[id]; ok {
			item.RemainingRetries = &retries
		}
		if showFailure && node.Kind == workflow.Planet && n.Status == workflow.NodeFailed {
			item.PlanetFailure = s.planetFailureFor(id)
		}
		if n.Valid {
			// A resumed star keeps the version of the attempt that published the seed.
			item.OutputAttemptNo = n.OutputAttemptNo
		}
		nodes = append(nodes, item)
	}
	slices.SortStableFunc(nodes, func(a, b notebookNode) int { return cmp.Compare(b.seq, a.seq) })

	// Keep identities and counters whole, even when a single producer's
	// outputs would fill the entire summary. Never clip a digest or a key.
	partial := shortened
	for i := range nodes {
		out.Nodes = nodes[:i+1]
		if data, _ := json.Marshal(out); len(data) > limit {
			out.Nodes, partial = nodes[:i], true
			break
		}
	}
	for id := range a.RemainingReworks {
		if q.c.shouldWithholdInput(id) {
			delete(a.RemainingReworks, id)
		}
	}
	out.RemainingReworks = a.RemainingReworks
	if data, _ := json.Marshal(out); len(data) > limit {
		out.RemainingReworks, partial = nil, true
	}
	ports := workflowPortReader{notebookReader: q, access: guide.deliveryAccess}
	for i := range out.Nodes {
		node := &out.Nodes[i]
		if node.OutputAttemptNo == 0 {
			continue
		}
		for _, port := range w.Nodes[node.NodeID].Outputs {
			if q.c.shouldWithholdInput(port.PortID) || q.c.shouldWithholdInput(port.SHA256) {
				continue
			}
			node.Outputs = append(node.Outputs, ports.describe(node.NodeID, port))
			if data, _ := json.Marshal(out); len(data) > limit {
				node.Outputs = node.Outputs[:len(node.Outputs)-1]
				return out, true
			}
		}
	}
	return out, partial
}
