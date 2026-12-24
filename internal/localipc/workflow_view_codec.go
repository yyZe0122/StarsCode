package localipc

import (
	"slices"
	"strconv"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func decodeWorkflowViewResult(v object, id string) (any, error) {
	if len(v) != 1 {
		return nil, errWorkflowResult
	}
	if raw := v["workflow_subscription"]; raw != nil {
		var s WorkflowSubscription
		o, err := parseObject(raw)
		if err != nil || o.decode(map[string]any{
			"subscription_id": &s.SubscriptionID, "tree_id": &s.TreeID, "after_state_seq": (*wireSequence)(&s.AfterStateSeq),
		}, nil) != nil || s.SubscriptionID != id || !hexIDPattern.MatchString(s.TreeID) {
			return nil, errWorkflowResult
		}
		return WorkflowSubscribeResult{s}, nil
	}
	var p WorkflowPage
	o, err := parseObject(v[WorkflowView])
	if err != nil || o.decode(map[string]any{
		"tree_id": &p.TreeID, "head_seq": (*wireSequence)(&p.HeadSeq), "state_seq": (*wireSequence)(&p.StateSeq), "items": &p.Items,
	}, map[string]any{"next_after_key": (*unicodeText)(&p.NextAfterKey)}) != nil ||
		!hexIDPattern.MatchString(p.TreeID) || p.StateSeq == 0 || p.StateSeq > p.HeadSeq ||
		!validWorkflowItems(p.Items, p.TreeID, p.StateSeq, false) || o["next_after_key"] != nil && p.NextAfterKey != p.Items[len(p.Items)-1].Key {
		return nil, errWorkflowResult
	}
	return WorkflowViewResult{p}, nil
}

func decodeWorkflowDelta(o object) (Frame, error) {
	var f WorkflowDeltaFrame
	if o.decode(map[string]any{
		"subscription_id": &f.SubscriptionID, "tree_id": &f.TreeID, "prev_state_seq": (*wireSequence)(&f.PrevStateSeq),
		"state_seq": (*wireSequence)(&f.StateSeq), "changes": &f.Changes,
	}, nil) != nil || !validRequestID(f.SubscriptionID) || !hexIDPattern.MatchString(f.TreeID) ||
		f.StateSeq <= f.PrevStateSeq || !validWorkflowItems(f.Changes, f.TreeID, f.StateSeq, true) {
		return nil, errWorkflowResult
	}
	return f, nil
}

// MatchesSeed checks all references to the star's immutable publication,
// both within one frame and after the client has assembled separate pages.
func (n *WorkflowNode) MatchesSeed(star *WorkflowNode) bool {
	for _, in := range n.Inputs {
		if in.NodeID != star.NodeID {
			continue
		}
		if in.AttemptNo != star.OutputAttemptNo || !slices.Contains(star.Outputs, workflow.Output{
			PortID: in.OutputPort, TypeID: in.TypeID, Modality: in.Modality, Bytes: in.Bytes, SHA256: in.SHA256,
		}) {
			return false
		}
	}
	return true
}

func validWorkflowItems(items []WorkflowItem, treeID string, seq int64, delta bool) bool {
	// Gates share the root task but have no attempt. The star may be on
	// another page or absent from a delta.
	var star *WorkflowNode
	for _, item := range items {
		if n := item.Node; n != nil && n.TaskID == treeID && n.AttemptNo > 0 {
			if star != nil || len(n.Inputs) != 0 {
				return false
			}
			star = n
		}
	}
	var last string
	var lost bool
	for _, item := range items {
		if item.Pending != nil {
			lost = item.Pending.Kind == "lost_run"
		}
		if item.Key <= last || item.Deleted && !delta ||
			item.State != nil && (item.State.RequirementsSeq > seq || lost && item.State.CanSupplement) ||
			item.Node != nil && (item.Node.AdmissionSeq > seq || item.Node.ReviewSeq > seq) ||
			item.Edge != nil && item.Edge.ReviewSeq > seq || item.Pending != nil && item.Pending.ReviewSeq > seq {
			return false
		}
		last = item.Key
		n := item.Node
		if n == nil || n == star {
			continue
		}
		if star != nil && !n.MatchesSeed(star) {
			return false
		}
		// Only the star retains a publication across attempts.
		if len(n.Outputs) != 0 && n.OutputAttemptNo != n.AttemptNo {
			return false
		}
		for _, out := range n.Outputs {
			if !out.ValidVideoSource(n.Inputs) {
				return false
			}
		}
	}
	return last != ""
}

// Decode exactly one public value selected by its stable key. Never accept a
// runtime or an opaque operation payload in place of an item.
func (i *WorkflowItem) UnmarshalJSON(raw []byte) error {
	var v WorkflowItem
	o, err := parseObject(raw)
	if err != nil || o.take("key", (*unicodeText)(&v.Key)) != nil || len(o) != 1 || !validWorkflowKey(v.Key) {
		return errWorkflowResult
	}
	switch {
	case o["deleted"] != nil:
		if v.Key == "graph" || v.Key == "state" || o.take("deleted", &v.Deleted) != nil || !v.Deleted {
			return errWorkflowResult
		}
	case v.Key == "graph":
		err = o.take("graph", &v.Graph)
	case v.Key == "state":
		err = o.take("state", &v.State)
	case v.Key == "pending":
		err = o.take("pending", &v.Pending)
	case strings.HasPrefix(v.Key, "node/"):
		if o.take("node", &v.Node) != nil || v.Key != "node/"+v.Node.NodeID {
			return errWorkflowResult
		}
	case strings.HasPrefix(v.Key, "edge/"):
		if o.take("edge", &v.Edge) != nil || v.Key != "edge/"+v.Edge.EdgeID {
			return errWorkflowResult
		}
	}
	if err != nil {
		return errWorkflowResult
	}
	*i = v
	return nil
}

func (s *WorkflowState) UnmarshalJSON(raw []byte) error {
	*s = WorkflowState{}
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"total_attempts": &s.TotalAttempts, "remaining_attempts": &s.RemainingAttempts,
		"can_seed": &s.CanSeed, "can_complete": &s.CanComplete, "complete_requested": &s.CompleteRequested,
		"completed": &s.Completed, "terminated": &s.Terminated,
	}, map[string]any{
		"run_id": &s.RunID, "in_flight": (*unicodeText)(&s.InFlight), "can_supplement": &s.CanSupplement,
		"pending_requirements": &s.PendingRequirements, "requirements_seq": (*wireSequence)(&s.RequirementsSeq),
		"followup_attempts": &s.FollowupAttempts,
		"strict_acceptance": &s.StrictAcceptance, "acceptance": &s.Acceptance,
	}) != nil ||
		o["run_id"] != nil && !hexIDPattern.MatchString(s.RunID) || o["in_flight"] != nil && !driver.ValidProfileID(s.InFlight) ||
		o["can_supplement"] != nil && (!s.CanSupplement || s.CompleteRequested || s.Completed || s.Terminated) ||
		o["requirements_seq"] != nil && s.RequirementsSeq == 0 ||
		o["pending_requirements"] != nil && (s.PendingRequirements <= 0 || int64(s.PendingRequirements) > s.RequirementsSeq ||
			int64(s.PendingRequirements) > 1<<53-1 || s.CanComplete || s.CompleteRequested || s.Completed) ||
		s.TotalAttempts < 0 || s.TotalAttempts > 1024 || s.RemainingAttempts < 0 || s.RemainingAttempts > 1024-s.TotalAttempts ||
		o["followup_attempts"] != nil && (s.FollowupAttempts <= 0 || s.FollowupAttempts >= s.TotalAttempts) ||
		s.Completed && s.Terminated || s.Acceptance != nil && !s.Acceptance.validFor(*s) {
		return errWorkflowResult
	}
	return nil
}

// Public workflow frames carry counts only. The notebook owns the evidence.
func (a *WorkflowAcceptance) UnmarshalJSON(raw []byte) error {
	var counts WorkflowAcceptance
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"verified": &counts.Verified, "unverified": &counts.Unverified, "failed": &counts.Failed,
	}, map[string]any{"accepted_gaps": &counts.AcceptedGaps}) != nil {
		return errWorkflowResult
	}
	*a = counts
	return nil
}

func (a WorkflowAcceptance) validFor(s WorkflowState) bool {
	if !(s.CompleteRequested || s.Completed) || s.Terminated ||
		a.AcceptedGaps != (s.StrictAcceptance && a.Unverified > 0 && a.Failed == 0) {
		return false
	}
	var total int64
	for _, n := range []int{a.Verified, a.Unverified, a.Failed} {
		if n < 0 || int64(n) > 1<<53-1 {
			return false
		}
		total += int64(n)
	}
	return total > 0 && total <= 1<<53-1
}

func (n *WorkflowNode) UnmarshalJSON(raw []byte) error {
	*n = WorkflowNode{}
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"node_id": (*unicodeText)(&n.NodeID), "status": &n.Status, "valid": &n.Valid, "attempt_no": &n.AttemptNo,
		"retries": &n.Retries, "remaining_retries": &n.RemainingRetries, "ready": &n.Ready, "unmet": &n.Unmet,
		"cancel_requested": &n.CancelRequested,
	}, map[string]any{
		"run_id": &n.RunID, "task_id": &n.TaskID, "admission_seq": (*wireSequence)(&n.AdmissionSeq),
		"interaction_id": &n.InteractionID, "review": &n.Review, "review_seq": (*wireSequence)(&n.ReviewSeq),
		"inputs": &n.Inputs, "outputs": &n.Outputs, "output_attempt_no": &n.OutputAttemptNo,
	}) != nil || o["run_id"] != nil && !hexIDPattern.MatchString(n.RunID) || o["task_id"] != nil && !hexIDPattern.MatchString(n.TaskID) ||
		n.AttemptNo < 0 || n.AttemptNo > 1024 || n.Retries < 0 || n.Retries > 8 || n.RemainingRetries < 0 || n.RemainingRetries > 8-n.Retries ||
		o["review"] != nil && n.Review != workflow.Approved && n.Review != workflow.ChangesRequested ||
		(len(n.Outputs) > 0) != (o["output_attempt_no"] != nil) ||
		len(n.Outputs) > 0 && (n.OutputAttemptNo < 1 || n.OutputAttemptNo > n.AttemptNo) {
		return errWorkflowResult
	}
	switch n.Status {
	case workflow.NodePending, workflow.NodeRunning, workflow.NodeWaiting, workflow.NodeCompleted, workflow.NodeFailed,
		workflow.NodeCancelled, workflow.NodeInvalidated, workflow.Approved, workflow.ChangesRequested:
	default:
		return errWorkflowResult
	}
	if o["interaction_id"] != nil {
		id, err := strconv.ParseInt(n.InteractionID, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != n.InteractionID {
			return errWorkflowResult
		}
	}
	// Only human gates pin inputs without an execution attempt.
	inputs := workflow.PortBudget{GateInputs: n.AttemptNo == 0}
	var outputs workflow.PortBudget
	for _, in := range n.Inputs {
		if !driver.ValidProfileID(in.NodeID) || in.AttemptNo < 1 || in.AttemptNo > 1024 ||
			!driver.ValidProfileID(in.OutputPort) || !driver.ValidProfileID(in.InputPort) || !driver.ValidProfileID(in.TypeID) ||
			!driver.ValidProfileRevision(in.SHA256) || !inputs.AddInput(in.Modality, in.Bytes) {
			return errWorkflowResult
		}
	}
	for _, out := range n.Outputs {
		if !driver.ValidProfileID(out.PortID) || !driver.ValidProfileID(out.TypeID) || !driver.ValidProfileRevision(out.SHA256) ||
			!outputs.Add(out.Modality, out.Bytes) {
			return errWorkflowResult
		}
	}
	return nil
}

func (e *WorkflowEdge) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"edge_id": (*unicodeText)(&e.EdgeID), "traversed": &e.Traversed, "reworks": &e.Reworks, "remaining_reworks": &e.RemainingReworks,
	}, map[string]any{"review_seq": (*wireSequence)(&e.ReviewSeq)}) != nil ||
		e.Reworks < 0 || e.Reworks > 8 || e.RemainingReworks < 0 || e.RemainingReworks > 8-e.Reworks {
		return errWorkflowResult
	}
	return nil
}

func (p *WorkflowPending) UnmarshalJSON(raw []byte) error {
	o, err := parseObject(raw)
	if err != nil || o.decode(map[string]any{
		"kind": &p.Kind, "pending_id": &p.PendingID, "run_id": &p.RunID, "actions": &p.Actions,
	}, map[string]any{
		"reason": &p.Reason, "node_id": (*unicodeText)(&p.NodeID), "edge_id": (*unicodeText)(&p.EdgeID), "attempt_no": &p.AttemptNo, "review_seq": (*wireSequence)(&p.ReviewSeq),
	}) != nil || !hexIDPattern.MatchString(p.PendingID) || !hexIDPattern.MatchString(p.RunID) ||
		o["node_id"] != nil && !driver.ValidProfileID(p.NodeID) || o["edge_id"] != nil && !driver.ValidProfileID(p.EdgeID) ||
		p.AttemptNo < 0 || p.AttemptNo > 1024 || len(p.Actions) == 0 {
		return errWorkflowResult
	}
	if p.Kind == "lost_run" && (p.Reason == "" || p.Reason == "lost_run" || p.Reason == "run_unresolved") &&
		len(p.Actions) == 1 && p.Actions[0] == "resolve_run" {
		return nil
	}
	if p.Kind != "needs_decision" {
		return errWorkflowResult
	}
	if workflow.IsResumeRejection(p.Reason) {
		if p.NodeID == "" || p.AttemptNo == 0 || p.EdgeID != "" || o["review_seq"] != nil ||
			len(p.Actions) != 2 || p.Actions[0] != "continue" || p.Actions[1] != "terminate" {
			return errWorkflowResult
		}
		return nil
	}
	switch p.Reason {
	case workflow.TotalAttemptsExhausted, workflow.NodeRetriesExhausted, workflow.ReworksExhausted,
		workflow.NoLegalNext, workflow.NoProgress, workflow.RunCancelled, workflow.SupervisorRequest, workflow.WriteUnconfirmed:
	default:
		return errWorkflowResult
	}
	seen := make(map[string]bool)
	for _, action := range p.Actions {
		if seen[action] || action != "continue" && action != "redirect" && action != "amend" && action != "terminate" {
			return errWorkflowResult
		}
		seen[action] = true
	}
	return nil
}
