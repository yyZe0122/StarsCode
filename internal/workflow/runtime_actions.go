package workflow

import (
	"errors"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
)

const (
	TotalAttemptsExhausted = "total_attempts_exhausted"
	NodeRetriesExhausted   = "node_retries_exhausted"
	ReworksExhausted       = "reworks_exhausted"
	NoLegalNext            = "no_legal_next"
	NoProgress             = "no_progress"
	RunCancelled           = "run_cancelled"
	SupervisorRequest      = "supervisor_request"
	WriteUnconfirmed       = "write_unconfirmed"
)

type Actions struct {
	InputTooLarge     []string       `json:"-"` // tool diagnostic only, never a new decision reason
	Ready             []string       `json:"ready"`
	Reworks           []ReworkAction `json:"reworks"`
	CanSeed           bool           `json:"can_seed"`
	CanComplete       bool           `json:"can_complete"`
	Unmet             []string       `json:"unmet"`
	RemainingAttempts int            `json:"remaining_attempts"`
	RemainingRetries  map[string]int `json:"remaining_retries"`
	RemainingReworks  map[string]int `json:"remaining_reworks"`
	Blocked           *Decision      `json:"blocked,omitempty"`
}

// Only stage and artifact dependencies participate in completion (backwards)
// and invalidation (forwards). Delegation never bypasses these dependencies.
func (g ExecutionGraph) closure(ids []string, backwards bool) map[string]bool {
	seen := make(map[string]bool)
	var visit func(string)
	visit = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		for _, e := range g.Edges {
			if e.Kind != Precedes && e.Kind != Artifact {
				continue
			}
			from, to := e.From, e.To
			if backwards {
				from, to = to, from
			}
			if from == id {
				visit(to)
			}
		}
	}
	for _, id := range ids {
		visit(id)
	}
	return seen
}

var errInputTooLarge = errors.New("workflow_input_too_large")

// The graph validator guarantees one delegate per planet and one typed
// producer per input. Preserve canonical edge order when pinning versions.
func (r *Runtime) inputs(n Node) ([]Input, error) {
	var inputs []Input
	budget := PortBudget{GateInputs: n.Kind == HumanGate}
	for _, e := range r.Graph.Edges {
		if e.To != n.NodeID || e.Kind == Rework {
			continue
		}
		s := r.Nodes[e.From]
		if !s.Valid {
			return nil, ErrConflict
		}
		if e.Kind != Artifact {
			continue
		}
		i, ok := slices.BinarySearchFunc(s.Outputs, e.OutputPort, func(o Output, port string) int {
			return strings.Compare(o.PortID, port)
		})
		if !ok {
			return nil, ErrConflict
		}
		o := s.Outputs[i]
		if !budget.AddInput(o.Modality, o.Bytes) {
			if o.Modality == agentprofile.Text {
				return nil, errInputTooLarge
			}
			return nil, ErrConflict
		}
		inputs = append(inputs, Input{
			NodeID: e.From, AttemptNo: s.OutputAttemptNo, OutputPort: o.PortID, InputPort: e.InputPort,
			TypeID: o.TypeID, Modality: o.Modality, SHA256: o.SHA256, Bytes: o.Bytes,
		})
	}
	return inputs, nil
}

// Actions and the admission checks use the same ordered frontier. A blocked
// run may finish, but only the finish row opens the durable decision.
func (r *Runtime) Actions() Actions {
	open := r.Root.Seq != 0 && r.InFlight == "" && !r.CompleteRequested && !r.Nodes[r.star].CancelRequested && r.pause == nil
	a := r.actions(open, r.maxTotalAttempts-r.TotalAttempts)
	if r.pause != nil {
		a.Blocked = r.pause
	}
	a.restrict(r.redirect)
	return a
}

// Apply a direction only after checking the complete required closure.
// Admission and preflight must also agree after a run with no progress.
func (a *Actions) restrict(d redirect) {
	if d == (redirect{}) {
		return
	}
	a.CanSeed, a.CanComplete = false, false
	a.Ready = slices.DeleteFunc(a.Ready, func(id string) bool { return id != d.nodeID })
	a.Reworks = slices.DeleteFunc(a.Reworks, func(e ReworkAction) bool { return e != d.rework })
}

func (r *Runtime) actions(open bool, remaining int) Actions {
	a := Actions{
		Ready: []string{}, Reworks: []ReworkAction{}, Unmet: []string{},
		RemainingAttempts: remaining, RemainingRetries: make(map[string]int), RemainingReworks: make(map[string]int),
	}
	for _, n := range r.Graph.Nodes {
		s := r.Nodes[n.NodeID]
		if n.Kind == Star {
			a.CanSeed = open && r.Root.Seq != 0 && (s.AttemptNo == 1 || r.RecoveringSeed) && len(n.Outputs) != 0 && len(s.Outputs) == 0
			continue
		}
		if n.Kind == Planet {
			a.RemainingRetries[n.NodeID] = r.maxRetries[n.NodeID] - s.Retries
		}
		if !s.Valid && (r.required[n.NodeID] || r.InFlight == n.NodeID) {
			a.Unmet = append(a.Unmet, n.NodeID)
		}
		if !open || s.Valid || s.Status == ChangesRequested ||
			n.Kind == Planet && (remaining == 0 || s.Status == NodeFailed && a.RemainingRetries[n.NodeID] == 0) {
			continue
		}
		if _, err := r.inputs(n); err == nil {
			a.Ready = append(a.Ready, n.NodeID)
		} else if err == errInputTooLarge {
			a.InputTooLarge = append(a.InputTooLarge, n.NodeID)
		}
	}
	for _, e := range r.Graph.Edges {
		if e.Kind != Rework {
			continue
		}
		a.RemainingReworks[e.EdgeID] = r.maxReworks[e.EdgeID] - r.Reworks[e.EdgeID]
		if s := r.Nodes[e.From]; open && s.Status == ChangesRequested && a.RemainingReworks[e.EdgeID] > 0 &&
			(!r.Supervised || s.Review == ChangesRequested && s.ReviewSeq > 0 && remaining >= r.reworkCost(e)) {
			a.Reworks = append(a.Reworks, ReworkAction{e.EdgeID, s.ReviewSeq})
		}
	}
	a.CanComplete = open && len(a.Unmet) == 0 && r.PendingRequirements() == 0
	// A supervisor can read and address new requirements after the graph
	// itself is satisfied. Only a missing graph prerequisite has a blocker.
	if open && len(a.Unmet) != 0 {
		if d := r.blocker(a); d != nil {
			a.Blocked = d
			a.CanSeed, a.Ready, a.Reworks = false, []string{}, []ReworkAction{}
		}
	}
	return a
}

func (r *Runtime) atNode(reason, id string) *Decision {
	s := r.Nodes[id]
	return &Decision{Reason: reason, NodeID: id, AttemptNo: s.AttemptNo, ReviewSeq: s.ReviewSeq}
}

func (r *Runtime) blocker(a Actions) *Decision {
	// An optional branch can neither force a stop nor mask a blocked
	// prerequisite. A final admitted attempt may still pass gates and finish.
	var unfunded string
	for _, id := range a.Unmet {
		s := r.Nodes[id]
		if s.Status == NodeFailed && a.RemainingRetries[id] == 0 {
			return r.atNode(NodeRetriesExhausted, id)
		}
		if s.Status == ChangesRequested && !slices.ContainsFunc(a.Reworks, func(action ReworkAction) bool {
			return action.ReviewSeq == s.ReviewSeq
		}) {
			for _, e := range r.Graph.Edges {
				if r.Supervised && e.Kind == Rework && e.From == id && a.RemainingReworks[e.EdgeID] > 0 &&
					a.RemainingAttempts < r.reworkCost(e) {
					return r.atNode(TotalAttemptsExhausted, id)
				}
			}
			for _, e := range r.Graph.Edges {
				if e.Kind == Rework && e.From == id {
					return &Decision{Reason: ReworksExhausted, EdgeID: e.EdgeID, AttemptNo: s.AttemptNo, ReviewSeq: s.ReviewSeq}
				}
			}
			return r.atNode(NoLegalNext, id)
		}
		if a.RemainingAttempts == 0 && unfunded == "" {
			n, _ := r.Graph.Node(id)
			if _, err := r.inputs(n); s.Status == ChangesRequested || n.Kind == Planet && err == nil {
				unfunded = id
			}
		}
	}
	if unfunded != "" {
		return r.atNode(TotalAttemptsExhausted, unfunded)
	}
	for _, id := range a.Ready {
		if r.required[id] {
			return nil
		}
	}
	for _, e := range r.Graph.Edges {
		if e.Kind == Artifact && e.From == r.star && a.CanSeed && r.required[e.To] ||
			e.Kind == Rework && r.required[e.From] && r.Nodes[e.From].Status == ChangesRequested {
			return nil
		}
	}
	return r.atNode(NoLegalNext, a.Unmet[0])
}

func (r *Runtime) finishDecision(state string) *Decision {
	if state == NodeCancelled {
		return r.atNode(RunCancelled, r.star)
	}
	remaining := r.maxTotalAttempts - r.TotalAttempts
	if remaining == 0 {
		// Prefer the blocked stage or review over the cost of a new root.
		if d := r.actions(true, 0).Blocked; d != nil {
			return d
		}
		return r.atNode(TotalAttemptsExhausted, r.star)
	}
	if !r.progress {
		return r.atNode(NoProgress, r.star)
	}
	// Reserve the next supervisor's cost for this check only. It is charged
	// exactly once, if and when the next run.started is committed.
	return r.actions(true, remaining-1).Blocked
}
