package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
)

type redirect struct {
	nodeID string
	rework ReworkAction
}

func pendingID(treeID, kind, instanceID, runID string, seq int64) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%q/%s/%q/%q/%d", treeID, kind, instanceID, runID, seq))
	return hex.EncodeToString(sum[:16])
}

// Supplements advance the graph without replacing a pending decision.
func (r *Runtime) PendingID() string {
	if r.NeedsDecision == nil {
		return ""
	}
	return pendingID(r.TreeID, "needs_decision", "", "", r.LastSettlementSeq)
}

// Core checks the original generation and absence of a local lease. Use the
// admitted root's identity even if later rows have changed the graph.
func (r *Runtime) LostPendingID(originalInstanceID string) string {
	if r.Root.Seq == 0 || originalInstanceID == "" {
		return ""
	}
	return pendingID(r.TreeID, "lost_run", originalInstanceID, r.Root.RunID, r.Root.Seq)
}

// Only explicit local admission failures can suspend an automatic successor.
// The log and both graph read paths carry the same code, never error text.
func IsResumeRejection(reason string) bool {
	switch reason {
	case "session_connection_changed", "config_error", "credential_unavailable", "model_unavailable",
		"runtime_directory_error", "official_permission_unavailable",
		"unknown_provider", "unknown_model", "unknown_role", "permission_unsupported", "step_limit_unsupported":
		return true
	}
	return false
}

// The previous supervisor has already settled. A rejected successor has no
// invocation, so it cannot replace that result or spend another attempt.
func (r Runtime) RejectResume(seq int64, runID, reason string) (*Runtime, error) {
	if !IsResumeRejection(reason) || !r.progress || r.Nodes[r.star].RunID != runID {
		return nil, ErrConflict
	}
	if _, err := r.NextAttempt(r.star); err != nil {
		return nil, err
	}
	r.NeedsDecision = r.atNode(reason, r.star)
	r.LastSettlementSeq = seq
	return r.changed(seq)
}

// DecisionActions reserves a supervisor for inspection only. The frozen
// graph and all spent counters stay unchanged until a start is committed.
func (r *Runtime) DecisionActions() Actions {
	remaining := r.maxTotalAttempts - r.TotalAttempts
	if r.NeedsDecision == nil || remaining == 0 {
		return r.actions(false, remaining)
	}
	return r.actions(true, remaining-1)
}

// Core verifies the requested model against the actual selection and reads
// the private input before dispatch. Only admission replaces the node state.
func (r *Runtime) NextOverride(nodeID string) AttemptOverride {
	if r.Terminated || r.Completed {
		return AttemptOverride{}
	}
	return r.Nodes[nodeID].next
}

func raiseLimits(current, changes map[string]int, maximum int) (map[string]int, error) {
	if changes == nil {
		return current, nil
	}
	if len(changes) == 0 {
		return nil, ErrConflict
	}
	next := maps.Clone(current)
	for id, limit := range changes {
		if old, ok := current[id]; !ok || limit <= old || limit > maximum {
			return nil, ErrConflict
		}
		next[id] = limit
	}
	return next, nil
}

func (r *Runtime) amend(c Control) error {
	if total := c.MaxTotalAttempts; total != nil {
		if *total <= r.maxTotalAttempts || *total > 1024 {
			return ErrConflict
		}
		r.maxTotalAttempts = *total
	}
	var err error
	if r.maxRetries, err = raiseLimits(r.maxRetries, c.MaxRetries, 8); err != nil {
		return err
	}
	if r.maxReworks, err = raiseLimits(r.maxReworks, c.MaxReworks, r.Graph.Limits.MaxReworksPerEdge); err != nil {
		return err
	}
	if c.NodeID != "" {
		n, ok := r.Graph.Node(c.NodeID)
		if !ok || n.Kind == HumanGate {
			return ErrConflict
		}
		s := r.Nodes[c.NodeID]
		if c.Model != "" {
			s.next.Model = c.Model
		}
		if c.InputSHA256 != "" {
			s.next.InputSHA256, s.next.InputBytes = c.InputSHA256, c.InputBytes
		}
		r.setNode(c.NodeID, s)
	}
	return nil
}

func (r *Runtime) accepts(c Control) bool {
	return r.NeedsDecision != nil && c.ExpectedStateSeq == r.StateSeq && c.PendingID == r.PendingID() && c.validArgs() &&
		(!IsResumeRejection(r.NeedsDecision.Reason) || c.Action == "continue" || c.Action == "terminate")
}

// SeedRecoveryPending describes the missing prerequisite, without granting
// publication on an idle tree or changing the original settlement decision.
func (r *Runtime) SeedRecoveryPending() bool {
	d, star := r.NeedsDecision, r.Nodes[r.star]
	if !r.Supervised || d == nil || r.Root.Seq != 0 || r.Completed || r.Terminated || r.redirect != (redirect{}) ||
		star.Status != NodeFailed || star.OutputAttemptNo != 0 || len(star.Outputs) != 0 {
		return false
	}
	switch d.Reason {
	case NoProgress, WriteUnconfirmed:
		if d.NodeID != r.star || d.AttemptNo != star.AttemptNo {
			return false
		}
	case NoLegalNext:
	default:
		return false
	}
	// Check the ordinary frontier even when no successor is funded yet.
	// Other legal actions, exhausted retries and oversized inputs keep their
	// existing decision paths.
	a := r.actions(true, max(1, r.maxTotalAttempts-r.TotalAttempts-1))
	if a.Blocked == nil || a.Blocked.Reason != NoLegalNext {
		return false
	}
	for _, id := range a.InputTooLarge {
		if r.required[id] {
			return false
		}
	}
	// Simulate just this action on the private frontier. It must unblock
	// the required graph, including any mandatory review or gate.
	a.CanSeed = true
	return r.blocker(a) == nil
}

// Keep this candidate private. Clearing the pending decision is part of the
// same transition as the new supervisor admission.
func (r Runtime) prepareControl(c Control) (*Runtime, error) {
	if !r.accepts(c) || c.Action == "terminate" {
		return nil, ErrConflict
	}
	if r.SeedRecoveryPending() {
		minimum := r.TotalAttempts + 1 + r.requiredPlanetAttempts()
		if minimum > r.maxTotalAttempts {
			if c.Action != "amend" || c.MaxTotalAttempts == nil || *c.MaxTotalAttempts < minimum ||
				c.NodeID != "" || c.MaxRetries != nil || c.MaxReworks != nil {
				return nil, ErrConflict
			}
			if err := r.amend(c); err != nil {
				return nil, err
			}
		} else if c.Action != "continue" {
			return nil, ErrConflict
		}
		r.NeedsDecision, r.RecoveringSeed = nil, true
		return &r, nil
	}
	switch c.Action {
	case "amend":
		if err := r.amend(c); err != nil {
			return nil, err
		}
	case "redirect":
		r.redirect = redirect{nodeID: c.NodeID, rework: ReworkAction{c.EdgeID, c.ReviewSeq}}
	}
	a := r.DecisionActions()
	a.restrict(r.redirect)
	onlyRequirements := r.PendingRequirements() > 0 && len(a.Unmet) == 0 && r.redirect == (redirect{})
	if !onlyRequirements && !a.CanComplete && !a.CanSeed && len(a.Ready) == 0 && len(a.Reworks) == 0 {
		return nil, ErrConflict
	}
	r.NeedsDecision = nil
	return &r, nil
}

func (r *Runtime) ControlAttempt(c Control) (Attempt, error) {
	next, err := r.prepareControl(c)
	if err != nil {
		return Attempt{}, err
	}
	return next.NextAttempt(r.star)
}

func (r *Runtime) StartControlled(seq int64, runID string, a Attempt, c Control) (*Runtime, error) {
	next, err := r.prepareControl(c)
	if err != nil {
		return nil, err
	}
	return next.Start(seq, runID, a)
}

func (r Runtime) Terminate(seq int64, c Control) (*Runtime, error) {
	if c.Action != "terminate" || !r.accepts(c) {
		return nil, ErrConflict
	}
	r.NeedsDecision, r.Terminated = nil, true
	return r.changed(seq)
}

// ResolveRun projects one human run.finished. No child result, review,
// publication or additional admission is inferred from a lost lease.
func (r Runtime) ResolveRun(seq int64, originalInstanceID, runID, state string, resolution Resolution) (*Runtime, error) {
	if !resolution.Confirmed || resolution.ExpectedStateSeq != r.StateSeq || resolution.PendingID == "" ||
		resolution.PendingID != r.LostPendingID(originalInstanceID) || runID != r.Root.RunID ||
		state != NodeFailed && state != NodeCancelled {
		return nil, ErrConflict
	}
	if id := r.InFlight; id != "" {
		s := r.Nodes[id]
		if s.Status == NodeWaiting {
			s.Status, s.InteractionID = NodeCancelled, ""
		} else {
			s.Status = state
			r.progress = true
		}
		r.setNode(id, s)
		r.InFlight = ""
	}
	next, err := r.Finish(seq, runID, state)
	if err != nil {
		return nil, err
	}
	if resolution.Terminate {
		next.NeedsDecision, next.Terminated = nil, true
	} else if next.NeedsDecision == nil {
		// Even if earlier work made progress a lost run never auto-resumes.
		next.NeedsDecision = next.atNode(NoProgress, next.star)
	}
	return next, nil
}
