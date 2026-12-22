package core

import (
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// A successful supervisor turn can leave the instance between turns. Only
// completion requested by this same root can make that settlement terminal.
// An empty status means the window does not corroborate the index.
func (c *Core) workflowSessionStatus(tree indexedSession, w session.WorkflowRunWindow) string {
	x := tree.index
	if w.StartSeq < 1 || w.StartSeq > tree.headSeq || (w.StartSeq == 1) != (x.Run == x.FirstRun) ||
		!idPattern.MatchString(x.Run) || !idPattern.MatchString(x.Instance) || w.InstanceID != x.Instance || w.State != x.State {
		return ""
	}
	root := ParentRef{TreeID: tree.TreeID, RunID: x.Run, TaskID: tree.TreeID, Seq: w.StartSeq}
	requested, last := false, w.StartSeq
	var settlement int64
	var status string
	for _, event := range w.Events {
		if event.Seq <= last || event.Seq > tree.headSeq {
			return ""
		}
		record, err := decodeTreeRecord(event)
		if err != nil {
			return ""
		}
		switch r := record.(type) {
		case workflowCompleteRecord:
			if requested || status != "" || r.Root != recordWorkflowCall(root) {
				return ""
			}
			requested = true
		case finishRecord:
			settlement = event.Seq
			if status != "" || event.Seq != w.EndSeq || r.RunID != x.Run || r.State != x.State ||
				r.State != completed && r.State != failed && r.State != cancelled || r.RunResolution != "" {
				return ""
			}
			if res := r.WorkflowResolution; res != nil {
				identity := workflow.Runtime{TreeID: tree.TreeID, Root: root}
				if !res.Confirmed || res.PendingID != identity.LostPendingID(x.Instance) || res.ExpectedStateSeq < last ||
					res.ExpectedStateSeq >= event.Seq || r.State == completed || res.Terminate == (r.NeedsDecision != nil) {
					return ""
				}
			}
			switch {
			case r.WorkflowResolution != nil && r.WorkflowResolution.Terminate:
				status = "terminated"
			case r.NeedsDecision != nil:
				status = "needs_decision"
			case requested && r.State == completed:
				status = completed
			default:
				status = "between_turns"
			}
		case workflowResumeRejectedRecord:
			settlement = event.Seq
			if status != "between_turns" || r.RunID != x.Run || r.InstanceID != x.Instance || !workflow.IsResumeRejection(r.Reason) {
				return ""
			}
			status = "needs_decision"
		case workflowSupplementRecord:
			if status != "needs_decision" && status != "between_turns" || r.Root != recordWorkflowCall(root) || r.ExpectedStateSeq != last {
				return ""
			}
		case workflowTerminatedRecord:
			identity := workflow.Runtime{TreeID: tree.TreeID, LastSettlementSeq: settlement, NeedsDecision: &workflow.Decision{}}
			if status != "needs_decision" || r.Control.Action != "terminate" ||
				r.Control.ExpectedStateSeq != last || r.Control.PendingID != identity.PendingID() {
				return ""
			}
			status = "terminated"
		default:
			return ""
		}
		last = event.Seq
	}
	if w.EndSeq != 0 {
		return status
	}
	if x.State != running {
		return ""
	}
	var live localipc.SessionSummary
	c.sessionStatus(tree, &live)
	if live.State == "unresolved" {
		return "lost_run"
	}
	return live.State
}
