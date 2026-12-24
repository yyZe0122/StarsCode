package workflow

import "github.com/yyZe0122/starscode/v2/internal/driver"

// FollowupRequirements includes already approved predecessors that a
// pending mandatory return can invalidate. Count each node only once,
// even when several reviews can invalidate the same downstream result.
func (r *Runtime) FollowupRequirements() []string {
	var targets []string
	for _, e := range r.Graph.Edges {
		if e.Kind == Rework && r.required[e.From] && r.Nodes[e.From].Status == ChangesRequested && r.Reworks[e.EdgeID] < r.maxReworks[e.EdgeID] {
			targets = append(targets, e.To)
		}
	}
	redo := r.Graph.closure(targets, false)
	var required []string
	for _, n := range r.Graph.Nodes {
		if n.Kind != Star && r.required[n.NodeID] && (!r.Nodes[n.NodeID].Valid || redo[n.NodeID]) {
			required = append(required, n.NodeID)
		}
	}
	return required
}

// Gates require a supervisor action but do not cost a graph attempt.
func (r *Runtime) requiredPlanetAttempts() int {
	count := 0
	for _, id := range r.FollowupRequirements() {
		if n, _ := r.Graph.Node(id); n.Kind == Planet {
			count++
		}
	}
	return count
}

// ReserveFollowup spends one graph attempt without admitting a node.
func (r Runtime) ReserveFollowup(seq int64, root driver.ParentRef) (*Runtime, error) {
	if !r.Supervised || root != r.Root || root.Seq == 0 || r.InFlight != "" || r.CompleteRequested ||
		r.Nodes[r.star].CancelRequested || r.NeedsDecision != nil || r.redirect != (redirect{}) ||
		r.Actions().Blocked != nil || r.Completed || r.Terminated {
		return nil, ErrConflict
	}
	if r.maxTotalAttempts-r.TotalAttempts <= r.requiredPlanetAttempts() {
		return nil, driver.TaskBudgetExceeded
	}
	r.TotalAttempts++
	r.FollowupAttempts++
	return r.changed(seq)
}
