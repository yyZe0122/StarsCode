package core

import (
	"context"
	"errors"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

// A Native stream emits one usage receipt on completion, including when
// neither counter was reported. A compact call has a separate sequence.
type planetUsageReceipt struct {
	seq   int64
	usage providerapi.Usage
}

type planetFailureReceipt struct {
	call   ParentRef
	endSeq int64
	detail localipc.PlanetFailure
}

func (r *planetFailureReceipt) Error() string { return r.detail.Reason }
func (r *planetFailureReceipt) Unwrap() error { return driver.SelectionError(r.detail.Reason) }

// The projection is updated only after publication, or by validated replay.
func (s *treeState) applyPlanetEvidence(seq int64, row outputRecord) {
	e := row.Event
	call := s.calls[e.TaskID]
	switch e.Type {
	case "tool_start", "tool_progress", "tool_end":
		call.toolActivity = true
		s.calls[e.TaskID] = call
	case "usage":
		if e.Purpose == "" && call.selection.Driver == driver.NativeID {
			call.planetUsage = &planetUsageReceipt{call.mainCall, *e.Usage}
			s.calls[e.TaskID] = call
		}
	case "task_end":
		if row.PlanetFailure != nil {
			node := s.nodes[e.TaskID]
			ref := ParentRef{TreeID: s.view.TreeID, RunID: row.RunID, TaskID: e.TaskID, Seq: call.seq}
			node.planetFailure = &planetFailureReceipt{ref, seq, *row.PlanetFailure}
			s.nodes[e.TaskID] = node
		}
	}
}

// A later admission clears the node receipt even if its start fails. An
// older admission's history is always read from its own terminal event.
func (s *treeState) planetFailureFor(nodeID string) *localipc.PlanetFailure {
	n := s.workflow.Nodes[nodeID]
	r := s.nodes[n.TaskID].planetFailure
	if n.Status != workflow.NodeFailed || r == nil || r.endSeq > s.workflow.HeadSeq ||
		n.CancelRequested && r.detail.Reason != string(driver.TaskBudgetExceeded) ||
		r.call != (ParentRef{TreeID: s.workflow.TreeID, RunID: n.RunID, TaskID: n.TaskID, Seq: n.AdmissionSeq}) {
		return nil
	}
	return &r.detail
}

func (row outputRecord) validPlanetEnd(seq int64) bool {
	return row.Event.Type == "task_end" && row.Event.State == driver.TaskFailed && row.AdmissionSeq != nil &&
		!row.BackendInterrupted && row.ReclaimError == "" && row.CandidateExhausted == nil &&
		row.PlanetFailure.ValidFor(*row.AdmissionSeq, seq, row.Failure)
}

func (s *treeState) validPlanetFailure(seq int64, row outputRecord) bool {
	id, f := row.Event.TaskID, row.PlanetFailure
	call := s.calls[id]
	if s.workflow == nil || !row.validPlanetEnd(seq) || !call.started || s.cancelledScope(s.nodes[id].parent) ||
		s.workflow.Nodes[s.workflow.InFlight].TaskID != id || *row.AdmissionSeq != call.seq ||
		f.CheckToolEffects != call.toolActivity {
		return false
	}
	// Active time expiry seals this child as failed via cancelFailure. A
	// wall deadline or a withdrawn subtree is cancelled, never a budget.
	if f.Reason == string(driver.TaskBudgetExceeded) {
		return call.cancelReason == "" || call.cancelReason == cancelFailure
	}
	if call.cancelReason != "" || f.CallSeq != call.mainCall {
		return false
	}
	if f.Reason != string(driver.OutputTruncated) {
		return true
	}
	if call.selection.Driver != driver.NativeID || call.planetUsage == nil || call.planetUsage.seq != f.CallSeq ||
		call.mainBudget != nil && call.mainBudget.MaxTokens != f.MaxOutputTokens {
		return false
	}
	u := call.planetUsage.usage
	matches := func(n *int64, field providerapi.UsageFields, count providerapi.TokenCount) bool {
		return (n != nil) == u.Has(field) && (n == nil || *n == int64(count))
	}
	return matches(f.OutputTokens, providerapi.UsageOutput, u.OutputTokens) &&
		matches(f.ReasoningTokens, providerapi.UsageReasoning, u.ReasoningTokens)
}

// Only typed causes can add detail. Never infer a stop reason from usage,
// a public failure code, the current configuration or the driver's text.
func (s *treeState) planetFailure(row outputRecord, err error) *localipc.PlanetFailure {
	if knownFailure(err) != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	call := s.calls[row.Event.TaskID]
	f := &localipc.PlanetFailure{Version: 1, CheckToolEffects: call.toolActivity}
	switch {
	case errors.Is(err, workflow.ErrInvalid):
		f.Reason, f.CallSeq = "workflow_output_invalid", call.mainCall
	case errors.Is(err, driver.TaskBudgetExceeded):
		f.Reason = string(driver.TaskBudgetExceeded)
	default:
		cut, ok := errors.AsType[*driver.PlanetTruncation](err)
		if !ok {
			return nil
		}
		f.Reason, f.CallSeq, f.MaxOutputTokens = string(driver.OutputTruncated), call.mainCall, cut.MaxOutputTokens
		if cut.OutputTokens != nil {
			f.OutputTokens = new(int64(*cut.OutputTokens))
		}
		if cut.ReasoningTokens != nil {
			f.ReasoningTokens = new(int64(*cut.ReasoningTokens))
		}
	}
	row.PlanetFailure = f
	if !s.validPlanetFailure(s.view.Seq+1, row) {
		return nil
	}
	return f
}
