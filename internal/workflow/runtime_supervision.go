package workflow

import "github.com/yyZe0122/starscode/v2/internal/driver"

// A return invalidates the target and its dependents. Leave enough attempts
// for the required graph, plus the return path of an optional reviewer.
// A gate doesn't cost an attempt and the current supervisor is already paid.
func (r *Runtime) reworkCost(edge Edge) int {
	redo := r.Graph.closure([]string{edge.To}, false)
	path := r.Graph.closure([]string{edge.From}, true)
	cost := 0
	for _, node := range r.Graph.Nodes {
		id := node.NodeID
		if node.Kind == Planet && (r.required[id] && (!r.Nodes[id].Valid || redo[id]) || path[id] && redo[id]) {
			cost++
		}
	}
	return cost
}

func (r *Runtime) Paused() bool { return r.pause != nil }

// RequestDecision freezes the current frontier. The model can finish its
// turn, but cannot consume the request or invent a new edge or permission.
func (r Runtime) RequestDecision(seq int64, root driver.ParentRef, expected int64) (*Runtime, error) {
	if !r.Supervised || root.Seq == 0 || root != r.Root || expected != r.StateSeq || r.InFlight != "" ||
		r.CompleteRequested || r.Nodes[r.star].CancelRequested || r.pause != nil {
		return nil, ErrConflict
	}
	r.pause = r.atNode(SupervisorRequest, r.star)
	return r.changed(seq)
}

// Core applies this only to the candidate for the very same failure or
// lost-lease row. Keep the original planet attempt if its parent also fails.
func (r Runtime) HoldWrite(call driver.ParentRef) (*Runtime, error) {
	if !r.Supervised || call.Seq == 0 || call != r.Root && !r.currentChild(call) {
		return nil, ErrConflict
	}
	if call != r.Root {
		r.pause = r.atNode(WriteUnconfirmed, r.InFlight)
	} else if r.pause == nil || r.pause.Reason != WriteUnconfirmed {
		r.pause = r.atNode(WriteUnconfirmed, r.star)
	}
	return &r, nil
}
