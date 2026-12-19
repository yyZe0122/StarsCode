package core

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const workflowPageBytes = driver.MaxTaskResultBytes

// A separate state page keeps model catalogs out of the ordinary frontier,
// including when many planets become ready at once. The tree lock is held.
func (c *Core) workflowModelPage(ctx context.Context, root *scheduledCall, nodeID, after string) (string, error) {
	s := root.run.tree.state
	n, ok := s.workflow.Graph.Node(nodeID)
	if !ok || !canAssignPlanet(s.workflow, n) || !slices.Contains(s.workflow.Actions().Ready, nodeID) {
		return "", driver.BindingMismatch
	}
	var offset int
	if after != "" {
		next, err := strconv.Atoi(after)
		if err != nil || next <= 0 || strconv.Itoa(next) != after {
			return "", driver.InvalidSelection
		}
		offset = next
	}
	at, budget := c.sampleBudget(root.run, s, []string{root.ref.TaskID})
	if !budget.available(at) {
		return "", driver.TaskBudgetExceeded
	}
	parent := s.childParent(root.ref.TaskID, root.adapter)
	return c.listPlanetModels(ctx, root, parent, *n.ProfileRef, &n, offset)
}

type workflowPage struct {
	StateSeq          int64                 `json:"state_seq,string"`
	StarID            string                `json:"star_id"`
	CanSeed           bool                  `json:"can_seed"`
	CanComplete       bool                  `json:"can_complete"`
	RemainingAttempts int                   `json:"remaining_attempts"`
	Ready             []string              `json:"ready"`
	Unmet             []string              `json:"unmet"`
	Reworks           []workflowPageRework  `json:"reworks"`
	RemainingRetries  map[string]int        `json:"remaining_retries"`
	RemainingReworks  map[string]int        `json:"remaining_reworks"`
	Blocked           *workflowPageDecision `json:"blocked,omitempty"`
	Nodes             []workflowPageNode    `json:"nodes"`
	SeedOutputs       []workflow.Port       `json:"seed_outputs,omitempty"`
	Artifacts         []workflowPageOutput  `json:"artifacts"`
	NextAfterID       string                `json:"next_after_id,omitempty"`
	Input             string                `json:"input,omitempty"`
}

type workflowPageNode struct {
	NodeID       string        `json:"node_id"`
	Kind         workflow.Kind `json:"kind"`
	Status       string        `json:"status"`
	Valid        bool          `json:"valid"`
	TaskID       string        `json:"task_id,omitempty"`
	AttemptNo    int           `json:"attempt_no,omitempty"`
	AdmissionSeq int64         `json:"admission_seq,omitempty,string"`
	Review       string        `json:"review,omitempty"`
	ReviewSeq    int64         `json:"review_seq,omitempty,string"`
	AutoModel    bool          `json:"auto_model,omitempty"`
}

type workflowPageRework struct {
	EdgeID    string `json:"edge_id"`
	From      string `json:"from"`
	To        string `json:"to"`
	ReviewSeq int64  `json:"review_seq,string"`
}

type workflowPageDecision struct {
	Reason       string   `json:"reason"`
	ErrorDetail  string   `json:"error_detail,omitempty"`
	NextAction   string   `json:"next_action"`
	HumanActions []string `json:"human_actions"`
	NodeID       string   `json:"node_id,omitempty"`
	EdgeID       string   `json:"edge_id,omitempty"`
	AttemptNo    int      `json:"attempt_no,omitempty"`
	ReviewSeq    int64    `json:"review_seq,omitempty,string"`
}

type workflowPublishedOutput workflow.Output

type workflowPageOutput struct {
	NodeID    string `json:"node_id"`
	AttemptNo int    `json:"attempt_no"`
	Valid     bool   `json:"valid"`
	workflowPublishedOutput
}

func workflowStatePage(r *workflow.Runtime, afterID string) (string, error) {
	return encodeWorkflowPage(r, afterID, "")
}

func workflowRootInput(r *workflow.Runtime, input string) (string, error) {
	return encodeWorkflowPage(r, "", input)
}

func encodeWorkflowPage(r *workflow.Runtime, afterID, input string) (string, error) {
	actions := r.Actions()
	// Bound the actual wire object, including its cursor. The initial user
	// instruction has its own admission limit and never appears on tool pages.
	for limit := 64; limit > 0; limit /= 2 {
		page, err := makeWorkflowPage(r, actions, afterID, limit)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(page)
		if err != nil {
			return "", err
		}
		if len(raw) > workflowPageBytes {
			continue
		}
		if input != "" {
			page.Input = input
			raw, err = json.Marshal(page)
		}
		return string(raw), err
	}
	return "", errStorage
}

func makeWorkflowPage(r *workflow.Runtime, a workflow.Actions, afterID string, limit int) (workflowPage, error) {
	p := workflowPage{
		StateSeq: r.StateSeq, StarID: r.Graph.StarID(), CanSeed: a.CanSeed, CanComplete: a.CanComplete,
		RemainingAttempts: a.RemainingAttempts, Ready: []string{}, Unmet: []string{}, Reworks: []workflowPageRework{},
		RemainingRetries: make(map[string]int), RemainingReworks: make(map[string]int),
		Nodes: []workflowPageNode{}, Artifacts: []workflowPageOutput{},
	}
	if d := a.Blocked; d != nil {
		p.Blocked = &workflowPageDecision{
			Reason: d.Reason, NodeID: d.NodeID, EdgeID: d.EdgeID, AttemptNo: d.AttemptNo, ReviewSeq: d.ReviewSeq,
			NextAction: "end_turn_and_wait_for_user",
		}
		if d.Reason == workflow.NoLegalNext {
			for _, id := range a.InputTooLarge {
				if slices.Contains(a.Unmet, id) {
					p.Blocked.NodeID, p.Blocked.ErrorDetail = id, "workflow_input_too_large"
					break
				}
			}
		}
		// Preview the same pure finish transition and human controls as
		// the workbench. A frozen limit may make even amend unavailable.
		finished, err := r.Finish(r.HeadSeq+1, r.Root.RunID, workflow.NodeCompleted)
		if err != nil {
			return workflowPage{}, err
		}
		_, _, pending := (workflowSnapshot{Runtime: finished}).status()
		if pending != nil {
			p.Blocked.HumanActions = pending.Actions
		}
	}
	// Nodes, edges and ports are canonical by ID. Give each output its own
	// position so even one producer with many ports can span multiple pages.
	// Hex keeps UTF-8 order and makes "/" an unambiguous separator that
	// sorts before every encoded byte, including when one ID prefixes another.
	segment := func(id string) string { return hex.EncodeToString([]byte(id)) }
	found, last := afterID == "", ""
	take := func(key string) bool {
		if !found {
			found = key == afterID
			return false
		}
		if limit == 0 {
			p.NextAfterID = last
			return false
		}
		limit--
		last = key
		return true
	}
	for _, n := range r.Graph.Nodes {
		id := n.NodeID
		if !take("node/" + segment(id)) {
			continue
		}
		s := r.Nodes[id]
		ready := slices.Contains(a.Ready, id)
		p.Nodes = append(p.Nodes, workflowPageNode{id, n.Kind, s.Status, s.Valid, s.TaskID, s.AttemptNo, s.AdmissionSeq, s.Review, s.ReviewSeq, ready && canAssignPlanet(r, n)})
		if ready {
			p.Ready = append(p.Ready, id)
		}
		if slices.Contains(a.Unmet, id) {
			p.Unmet = append(p.Unmet, id)
		}
		if left, ok := a.RemainingRetries[id]; ok {
			p.RemainingRetries[id] = left
		}
	}
	for _, e := range r.Graph.Edges {
		if e.Kind != workflow.Rework || !take("rework/"+segment(e.EdgeID)) {
			continue
		}
		p.RemainingReworks[e.EdgeID] = a.RemainingReworks[e.EdgeID]
		for _, action := range a.Reworks {
			if action.EdgeID == e.EdgeID {
				p.Reworks = append(p.Reworks, workflowPageRework{e.EdgeID, e.From, e.To, action.ReviewSeq})
				break
			}
		}
	}
	if a.CanSeed {
		star, _ := r.Graph.Node(p.StarID)
		for _, port := range star.Outputs {
			if take("seed/" + segment(port.PortID)) {
				p.SeedOutputs = append(p.SeedOutputs, port)
			}
		}
	}
	for _, n := range r.Graph.Nodes {
		s := r.Nodes[n.NodeID]
		for _, output := range s.Outputs {
			if take("version/" + segment(n.NodeID) + "/" + segment(output.PortID)) {
				p.Artifacts = append(p.Artifacts, workflowPageOutput{n.NodeID, s.OutputAttemptNo, s.Valid, workflowPublishedOutput(output)})
			}
		}
	}
	if !found {
		return workflowPage{}, driver.InvalidSelection
	}
	return p, nil
}
