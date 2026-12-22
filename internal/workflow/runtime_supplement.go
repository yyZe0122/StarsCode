package workflow

import (
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// Only sequences belong to the graph. The host keeps user text private and
// checks the current lease, tool policy and delivery receipts under its lock.
func (r *Runtime) CanSupplement() bool {
	return r.StateSeq > 0 && !r.CompleteRequested && !r.Completed && !r.Terminated &&
		(r.Root.Seq == 0 || !r.Nodes[r.star].CancelRequested)
}

func (r *Runtime) PendingRequirements() int { return len(r.pendingRequirements) }

func (r *Runtime) IsPendingRequirement(seq int64) bool {
	_, ok := slices.BinarySearch(r.pendingRequirements, seq)
	return ok
}

func (r Runtime) Supplement(seq, expected int64) (*Runtime, error) {
	if !r.CanSupplement() || expected != r.StateSeq {
		return nil, ErrConflict
	}
	r.RequirementsSeq = seq
	r.pendingRequirements = append(slices.Clip(r.pendingRequirements), seq)
	// A late arrival warrants one more supervision turn. Start clears this
	// flag, so merely leaving the same request unread cannot loop.
	r.progress = true
	return r.changed(seq)
}

func (r Runtime) AckRequirements(seq int64, root driver.ParentRef, through int64) (*Runtime, error) {
	i, found := slices.BinarySearch(r.pendingRequirements, through)
	if !found || root.Seq == 0 || root != r.Root || !r.CanSupplement() || r.pause != nil {
		return nil, ErrConflict
	}
	r.pendingRequirements = r.pendingRequirements[i+1:]
	r.progress = true
	return r.changed(seq)
}
