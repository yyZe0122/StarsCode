package workflow

import (
	"maps"
	"slices"
	"strconv"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

const (
	NodePending     = "pending"
	NodeRunning     = "running"
	NodeWaiting     = "waiting"
	NodeCompleted   = "completed"
	NodeFailed      = "failed"
	NodeCancelled   = "cancelled"
	NodeInvalidated = "invalidated"
)

type NodeState struct {
	Status          string   `json:"status"`
	Valid           bool     `json:"valid"`
	RunID           string   `json:"run_id,omitempty"`
	TaskID          string   `json:"task_id,omitempty"`
	AdmissionSeq    int64    `json:"admission_seq,omitempty"`
	AttemptNo       int      `json:"attempt_no,omitempty"`
	Retries         int      `json:"retries"`
	Inputs          []Input  `json:"inputs,omitempty"`
	Outputs         []Output `json:"outputs,omitempty"`
	OutputAttemptNo int      `json:"output_attempt_no,omitempty"`
	InteractionID   string   `json:"interaction_id,omitempty"`
	Review          string   `json:"review,omitempty"`
	ReviewSeq       int64    `json:"review_seq,omitempty"`
	CancelRequested bool     `json:"cancel_requested,omitempty"`

	next             AttemptOverride
	feedbackSeq      int64 // private human review bound by the chosen rework edge
	modelFeedbackSeq int64 // successful reviewing planet's task_end
	resultSeq        int64 // this attempt's successful task_end, including a pending review
}

// Runtime is one read-only projection. Transitions return candidates for the
// caller to install only after the corresponding physical row is confirmed.
// Unchanged graph data and immutable slices are shared across candidates.
type Runtime struct {
	Graph             ExecutionGraph
	TreeID            string
	HeadSeq           int64
	StateSeq          int64
	LastSettlementSeq int64 // run.finished or the decision opened by a rejected successor
	RequirementsSeq   int64 // last user supplement, retained after acknowledgement
	Root              driver.ParentRef
	Nodes             map[string]NodeState
	TotalAttempts     int
	FollowupAttempts  int
	Reworks           map[string]int
	InFlight          string
	CompleteRequested bool
	Completed         bool
	Terminated        bool
	NeedsDecision     *Decision
	Supervised        bool // frozen at first admission, independent of the strict acceptance preference
	RecoveringSeed    bool // derived from this run's committed control, never inherited

	star                string
	pause               *Decision // blocks changes immediately, becomes actionable only at settlement
	required            map[string]bool
	runs                map[string]int64 // run ID -> supervisor start sequence
	progress            bool
	pendingRequirements []int64
	maxTotalAttempts    int
	maxRetries          map[string]int
	maxReworks          map[string]int
	redirect            redirect
}

func NewRuntime(treeID string, g ExecutionGraph) (*Runtime, error) {
	if treeID == "" {
		return nil, driver.TaskParentMismatch
	}
	g, err := g.checkedCopy()
	if err != nil {
		return nil, err
	}
	r := &Runtime{
		TreeID: treeID, Graph: g, star: g.StarID(), runs: make(map[string]int64),
		Nodes: make(map[string]NodeState), Reworks: make(map[string]int),
		maxTotalAttempts: g.Limits.MaxTotalAttempts, maxRetries: make(map[string]int), maxReworks: make(map[string]int),
	}
	for _, n := range g.Nodes {
		r.Nodes[n.NodeID] = NodeState{Status: NodePending}
		if n.Kind == Planet {
			r.maxRetries[n.NodeID] = *n.MaxRetries
		}
	}
	for _, e := range g.Edges {
		if e.Kind == Rework {
			r.maxReworks[e.EdgeID] = e.MaxReworks
		}
	}
	// The graph validator requires every required node to reach a terminal.
	r.required = g.closure(g.TerminalIDs, true)
	return r, nil
}

// Advance accounts for ordinary rows such as streamed text and slot changes.
func (r Runtime) Advance(seq int64) (*Runtime, error) {
	if r.StateSeq == 0 || seq <= 0 || seq != r.HeadSeq+1 {
		return nil, invalid("seq", "expected the next physical tree sequence")
	}
	r.HeadSeq = seq
	return &r, nil
}

func (r Runtime) changed(seq int64) (*Runtime, error) {
	r.StateSeq = seq
	return r.Advance(seq)
}

func (r *Runtime) setNode(id string, state NodeState) {
	r.Nodes = maps.Clone(r.Nodes)
	r.Nodes[id] = state
}

func (r *Runtime) NextAttempt(nodeID string) (Attempt, error) {
	n, ok := r.Graph.Node(nodeID)
	if !ok || n.Kind == HumanGate {
		return Attempt{}, driver.TaskParentMismatch
	}
	if n.Kind == Star {
		if r.Root.Seq != 0 || r.Completed || r.Terminated || r.NeedsDecision != nil || r.TotalAttempts >= r.maxTotalAttempts {
			return Attempt{}, ErrConflict
		}
	} else if !slices.Contains(r.Actions().Ready, nodeID) {
		return Attempt{}, ErrConflict
	}
	inputs, _ := r.inputs(n)
	return Attempt{NodeID: nodeID, AttemptNo: r.Nodes[nodeID].AttemptNo + 1, Inputs: inputs}, nil
}

// A gate can inspect a producer from an earlier supervisor run.
func (r *Runtime) RunStartSeq(runID string) int64 { return r.runs[runID] }

func (r Runtime) Start(seq int64, runID string, a Attempt) (*Runtime, error) {
	want, err := r.NextAttempt(r.star)
	if err != nil || runID == "" || r.runs[runID] != 0 || a.NodeID != r.star || a.AttemptNo != want.AttemptNo || len(a.Inputs) != 0 {
		return nil, invalid("run", "invalid supervision start")
	}
	r.runs = maps.Clone(r.runs)
	r.runs[runID] = seq
	r.Root = driver.ParentRef{TreeID: r.TreeID, RunID: runID, TaskID: r.TreeID, Seq: seq}
	r.TotalAttempts++
	r.progress = false
	// A later supervisor inherits the original seed and its producing version.
	s := r.Nodes[r.star]
	s.RunID, s.TaskID, s.AdmissionSeq, s.AttemptNo = runID, r.TreeID, seq, a.AttemptNo
	s.Status, s.Valid, s.CancelRequested = NodeRunning, true, false
	s.next = AttemptOverride{}
	r.setNode(r.star, s)
	return r.changed(seq)
}

func (r Runtime) Seed(seq int64, root driver.ParentRef, outputs []Output) (*Runtime, error) {
	if root != r.Root || !r.Actions().CanSeed {
		return nil, ErrConflict
	}
	n, _ := r.Graph.Node(r.star)
	out, err := n.checkedOutputs(outputs, nil)
	if err != nil {
		return nil, err
	}
	s := r.Nodes[r.star]
	s.Outputs, s.OutputAttemptNo = out, s.AttemptNo
	r.setNode(r.star, s)
	r.progress = true
	return r.changed(seq)
}

// NodeForTask resolves a previously admitted child in this tree, across runs.
func (r *Runtime) NodeForTask(taskID string) (string, bool) {
	if taskID != "" && taskID != r.TreeID {
		for id, s := range r.Nodes {
			if s.TaskID == taskID {
				return id, true
			}
		}
	}
	return "", false
}

// NextFeedbackSeq identifies an optional private body. Only a confirmed
// admission replaces this node's state and consumes it, including on replay.
func (r *Runtime) NextFeedbackSeq(nodeID string) int64 { return r.Nodes[nodeID].feedbackSeq }

func (r *Runtime) NextModelFeedbackSeq(nodeID string) int64 { return r.Nodes[nodeID].modelFeedbackSeq }

// ResultSeq is private to the host. A pending review may have a short
// report, but its outputs do not become valid inputs until approval.
func (r *Runtime) ResultSeq(nodeID string) int64 {
	s := r.Nodes[nodeID]
	if s.Valid || s.Status == ChangesRequested {
		return s.resultSeq
	}
	return 0
}

func (r Runtime) Admit(seq int64, root driver.ParentRef, taskID string, a Attempt) (*Runtime, error) {
	if root != r.Root || a.NodeID == r.star || taskID == "" || taskID == r.TreeID {
		return nil, driver.TaskParentMismatch
	}
	s := r.Nodes[a.NodeID]
	if bound, ok := r.NodeForTask(taskID); ok && bound != a.NodeID || s.TaskID != "" && s.TaskID != taskID {
		return nil, driver.TaskParentMismatch
	}
	want, err := r.NextAttempt(a.NodeID)
	if err != nil || a.AttemptNo != want.AttemptNo || !slices.Equal(a.Inputs, want.Inputs) {
		return nil, invalid("attempt", "child is not ready or input versions changed")
	}
	if s.Status == NodeFailed {
		s.Retries++
	}
	r.setNode(a.NodeID, NodeState{
		Status: NodeRunning, RunID: root.RunID, TaskID: taskID, AdmissionSeq: seq,
		AttemptNo: a.AttemptNo, Inputs: want.Inputs, Retries: s.Retries,
	})
	r.TotalAttempts++
	r.InFlight = a.NodeID
	r.redirect = redirect{}
	return r.changed(seq)
}

func (r *Runtime) currentChild(call driver.ParentRef) bool {
	s := r.Nodes[r.InFlight]
	return s.Status == NodeRunning && call.TreeID == r.TreeID && call.RunID == s.RunID &&
		call.TaskID == s.TaskID && call.Seq == s.AdmissionSeq
}

func (g ExecutionGraph) RequiresReview(nodeID string) bool {
	return slices.ContainsFunc(g.Edges, func(e Edge) bool { return e.Kind == Rework && e.From == nodeID })
}

func (r Runtime) End(seq int64, child driver.ParentRef, state string, outputs []Output, review string) (*Runtime, error) {
	if !r.currentChild(child) || !driver.TaskTerminal(state).Valid() {
		return nil, driver.TaskParentMismatch
	}
	n, _ := r.Graph.Node(r.InFlight)
	s := r.Nodes[r.InFlight]
	s.Status = state
	if state == NodeCompleted {
		if s.CancelRequested || r.Nodes[r.star].CancelRequested {
			return nil, ErrConflict
		}
		out, err := n.checkedOutputs(outputs, s.Inputs)
		if err != nil {
			return nil, err
		}
		// End projects the committed decision. Only the publication parser
		// decides whether a new reply can request a return. Reinterpreting a
		// settled decision here would also change its recorded run finish.
		if review != Approved && review != ChangesRequested && (review != "" || r.Graph.RequiresReview(n.NodeID)) {
			return nil, n.invalid("review", "expected a structured decision")
		}
		s.Outputs, s.Review, s.resultSeq = out, review, seq
		if len(out) != 0 {
			s.OutputAttemptNo = s.AttemptNo
		}
		if review == ChangesRequested {
			s.Status, s.ReviewSeq = ChangesRequested, seq
		} else {
			s.Valid = true
		}
	} else if len(outputs) != 0 || review != "" {
		return nil, n.invalid("outputs", "unsuccessful attempt cannot publish")
	}
	r.setNode(r.InFlight, s)
	r.InFlight, r.progress = "", true
	return r.changed(seq)
}

func (r *Runtime) NextGate(nodeID string) (Gate, error) {
	n, ok := r.Graph.Node(nodeID)
	if !ok || n.Kind != HumanGate || !slices.Contains(r.Actions().Ready, nodeID) {
		return Gate{}, ErrConflict
	}
	inputs, _ := r.inputs(n)
	return Gate{NodeID: nodeID, Inputs: inputs}, nil
}

func (r Runtime) RequestGate(seq int64, root driver.ParentRef, id string, gate Gate) (*Runtime, error) {
	want, err := r.NextGate(gate.NodeID)
	if err != nil || root != r.Root || id != strconv.FormatInt(seq, 10) || !slices.Equal(gate.Inputs, want.Inputs) {
		return nil, invalid("gate", "invalid request, owner or input versions")
	}
	r.setNode(gate.NodeID, NodeState{
		Status: NodeWaiting, RunID: root.RunID, TaskID: root.TaskID, AdmissionSeq: root.Seq,
		InteractionID: id, Inputs: want.Inputs,
	})
	r.InFlight = gate.NodeID
	r.redirect = redirect{}
	return r.changed(seq)
}

func (r Runtime) AnswerGate(seq int64, root driver.ParentRef, id string, decision driver.ApprovalDecision) (*Runtime, error) {
	s := r.Nodes[r.InFlight]
	if root != r.Root || s.Status != NodeWaiting || id != s.InteractionID {
		return nil, ErrConflict
	}
	switch decision {
	case driver.Allow:
		s.Status, s.Review, s.Valid = Approved, Approved, true
	case driver.Deny:
		s.Status, s.Review, s.ReviewSeq = ChangesRequested, ChangesRequested, seq
	default:
		return nil, invalid("decision", "invalid approval decision")
	}
	r.setNode(r.InFlight, s)
	r.InFlight, r.progress = "", true
	return r.changed(seq)
}

func (r Runtime) Rework(seq int64, root driver.ParentRef, edgeID string, reviewSeq int64) (*Runtime, error) {
	if root != r.Root || !slices.Contains(r.Actions().Reworks, ReworkAction{edgeID, reviewSeq}) {
		return nil, ErrConflict
	}
	r.Reworks = maps.Clone(r.Reworks)
	r.Reworks[edgeID]++
	r.redirect = redirect{}
	r.Nodes = maps.Clone(r.Nodes)
	for _, e := range r.Graph.Edges {
		if e.EdgeID != edgeID {
			continue
		}
		target := r.Nodes[e.To]
		if source, _ := r.Graph.Node(e.From); source.Kind == HumanGate {
			target.feedbackSeq = reviewSeq
		} else {
			target.modelFeedbackSeq = reviewSeq
		}
		r.Nodes[e.To] = target
		// The source is a strict successor of the target. Invalidating this
		// closure consumes its decision on every competing back edge at once.
		for id := range r.Graph.closure([]string{e.To}, false) {
			s := r.Nodes[id]
			if s.Valid || s.Status == ChangesRequested {
				s.Valid, s.Status = false, NodeInvalidated
				s.Review, s.ReviewSeq = "", 0
				r.Nodes[id] = s
			}
		}
		break
	}
	r.progress = true
	return r.changed(seq)
}

func (r Runtime) Complete(seq int64, root driver.ParentRef) (*Runtime, error) {
	if root != r.Root || !r.Actions().CanComplete {
		return nil, ErrConflict
	}
	r.CompleteRequested = true
	return r.changed(seq)
}

// A cancelled approval is withdrawn with the cancellation row. A cancelled
// child still has to settle before the supervisor can finish.
func (r Runtime) Cancel(seq int64, call driver.ParentRef) (*Runtime, error) {
	id := r.InFlight
	if call == r.Root && call.Seq > 0 {
		id = r.star
	} else if !r.currentChild(call) {
		return nil, driver.TaskParentMismatch
	}
	s := r.Nodes[id]
	if s.CancelRequested || r.Nodes[r.star].CancelRequested {
		return nil, ErrConflict
	}
	s.CancelRequested = true
	r.setNode(id, s)
	if gate := r.Nodes[r.InFlight]; gate.Status == NodeWaiting {
		gate.Status = NodeCancelled
		r.Nodes[r.InFlight] = gate
		r.InFlight = ""
	}
	return r.changed(seq)
}

func (r Runtime) Finish(seq int64, runID, state string) (*Runtime, error) {
	s := r.Nodes[r.star]
	if r.Root.Seq == 0 || runID != r.Root.RunID || r.InFlight != "" || !driver.TaskTerminal(state).Valid() ||
		s.CancelRequested && state == NodeCompleted || r.CompleteRequested && r.PendingRequirements() != 0 {
		return nil, invalid("run", "invalid supervision finish")
	}
	s.Status = state
	r.setNode(r.star, s)
	r.Completed = r.CompleteRequested && state == NodeCompleted
	r.LastSettlementSeq = seq
	r.CompleteRequested = false
	r.Root = driver.ParentRef{}
	r.RecoveringSeed = false
	if r.pause != nil {
		r.NeedsDecision, r.pause = r.pause, nil
	} else if !r.Completed {
		r.NeedsDecision = r.finishDecision(state)
	}
	return r.changed(seq)
}
