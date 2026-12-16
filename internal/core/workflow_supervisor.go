package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Reject the entire batch before an ordinary sibling can be admitted.
func rejectWorkflowBatch(batch []driver.TaskWork) ([]driver.TaskResult, error) {
	if len(batch) == 0 {
		return nil, driver.InvalidSelection
	}
	results := make([]driver.TaskResult, len(batch))
	for i := range results {
		results[i].Err = driver.InvalidSelection
	}
	return results, nil
}

func (c *Core) dispatchWorkflow(ctx context.Context, root *scheduledCall, batch []driver.TaskWork) ([]driver.TaskResult, error) {
	if len(batch) != 1 || batch[0].Workflow == nil || batch[0].Spec != (driver.NodeSpec{}) ||
		batch[0].Workflow.Model != "" && batch[0].Workflow.Action != "step" ||
		batch[0].Prompt != "" || batch[0].Run != nil {
		return rejectWorkflowBatch(batch)
	}
	t := root.run.tree
	if !t.mu.lockUntil(ctx) {
		return nil, context.Cause(ctx)
	}
	defer t.mu.Unlock()
	if t.problem != nil {
		return nil, t.problem
	}
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	s := t.state
	if t.lease.Load() != root.run || !s.workflowRootReady(recordWorkflowCall(root.ref)) {
		return []driver.TaskResult{{Err: driver.TaskParentMismatch}}, nil
	}
	c.mu.Lock()
	active := root.run.root == root && root.held && c.allowedLocked(root)
	c.mu.Unlock()
	if !active {
		return []driver.TaskResult{{Err: driver.TaskParentMismatch}}, nil
	}
	if !root.adapter.caps.HostTasks || s.calls[root.ref.TaskID].selection.Permission&driver.Task == 0 {
		return []driver.TaskResult{{Err: driver.PermissionUnsupported}}, nil
	}

	work := batch[0]
	action := work.Workflow
	var after, models string
	var err error
	switch {
	case !work.Deadline.IsZero() && !time.Now().Before(work.Deadline):
		err = context.DeadlineExceeded
	case action.Action == "state" && action.NodeID != "":
		query := ctx
		if !work.Deadline.IsZero() {
			var cancel context.CancelFunc
			query, cancel = context.WithDeadline(ctx, work.Deadline)
			defer cancel()
		}
		models, err = c.workflowModelPage(query, root, action.NodeID, action.AfterID)
		err = workflowStepError(err)
	case action.Action == "state":
		after = action.AfterID
	case action.StateSeq != s.workflow.StateSeq:
		err = workflow.ErrConflict
	default:
		err = c.applyWorkflowAction(ctx, root, work)
	}
	if t.problem != nil {
		return nil, t.problem
	}
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if t.lease.Load() != root.run || !c.canExecute(root) {
		return nil, interactionCancellation(root)
	}
	if err == nil && models != "" {
		return []driver.TaskResult{{Text: models}}, nil
	}
	// Even a rejected choice (including premature completion) returns the
	// current frontier. Never pass a planet reply or an approval to the star.
	page, pageErr := workflowStatePage(s.workflow, after)
	if pageErr == driver.InvalidSelection && after != "" {
		err = pageErr
		page, pageErr = workflowStatePage(s.workflow, "")
	}
	if pageErr != nil {
		return nil, pageErr
	}
	return []driver.TaskResult{{Text: page, Err: err}}, nil
}

// The tree lock covers both the caller's state_seq check and publication.
// Child admission checks the same choice again under its own lock.
func (c *Core) applyWorkflowAction(ctx context.Context, root *scheduledCall, work driver.TaskWork) error {
	t, a := root.run.tree, work.Workflow
	s := t.state
	r := s.workflow
	if a.Action == "step" {
		node, _ := r.Graph.Node(a.NodeID)
		if node.Kind != workflow.HumanGate {
			// Only child execution inherits the tool deadline. Keep the
			// caller's context for the parent's wait to regain its slot.
			t.mu.Unlock()
			results, err := c.dispatchChildren(ctx, root, []driver.TaskWork{{
				Workflow: a, Deadline: work.Deadline, RunWorkflow: work.RunWorkflow,
			}})
			t.mu.Lock()
			if err != nil {
				return err
			}
			return workflowStepError(results[0].ForTool().Err)
		}
	}
	if !work.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, work.Deadline)
		defer cancel()
	}
	call := recordWorkflowCall(root.ref)
	switch a.Action {
	case "seed":
		outputs, err := c.publishWorkflowSeed(ctx, s, root.ref, a.Outputs)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return c.commitRunning(root, workflowSeeded, workflowSeedRecord{Root: call, Outputs: outputs})
	case "rework":
		if _, err := r.Rework(r.HeadSeq+1, root.ref, a.EdgeID, a.ReviewSeq); err != nil {
			return err
		}
		return c.commitRunning(root, workflowReworked, workflowReworkRecord{Root: call, EdgeID: a.EdgeID, ReviewSeq: a.ReviewSeq})
	case "complete":
		if _, err := r.Complete(r.HeadSeq+1, root.ref); err != nil {
			return err
		}
		return c.commitRunning(root, workflowCompleteRequested, workflowCompleteRecord{Root: call})
	case "step":
		if a.TaskID != "" || a.Model != "" {
			return driver.TaskParentMismatch
		}
		if c.bindInteractions == nil {
			return driver.ApprovalUnavailable
		}
		gate, err := r.NextGate(a.NodeID)
		if err != nil {
			return err
		}
		row := interactionRequestRecord{Gate: &gate, Effects: new(driver.Permission)}
		row.Kind = localipc.ApprovalKind
		detail, err := s.workflowGateDetail(gate)
		if err != nil {
			return err
		}
		_, err = c.requestInteraction(ctx, root, row, detail)
		return err
	default:
		return driver.InvalidSelection
	}
}

// A failed child can include arbitrary backend text or private paths.
func workflowStepError(err error) error {
	var selection driver.SelectionError
	var code localipc.CommandError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &selection):
		return selection
	case errors.As(err, &code):
		return code
	case errors.Is(err, workflow.ErrConflict):
		return workflow.ErrConflict
	case errors.Is(err, workflow.ErrInvalid):
		return workflow.ErrInvalid
	default:
		return errors.New("task_failed")
	}
}

func (s *treeState) workflowGateDetail(gate workflow.Gate) (localipc.InteractionDetail, error) {
	// The ledger pins inputs in edge order. Order only the private display
	// copy by input port so the summary and media list agree.
	if slices.ContainsFunc(gate.Inputs, func(in workflow.Input) bool { return in.Modality != agentprofile.Text }) {
		gate.Inputs = slices.Clone(gate.Inputs)
		slices.SortFunc(gate.Inputs, func(a, b workflow.Input) int { return strings.Compare(a.InputPort, b.InputPort) })
	}
	detail := localipc.InteractionDetail{Effects: new(uint8), Summary: workflowGateSummary(gate)}
	for _, in := range gate.Inputs {
		if in.Modality == agentprofile.Text {
			continue
		}
		ref, ok := s.workflowInputMedia(in)
		if !ok {
			return localipc.InteractionDetail{}, errStorage
		}
		detail.Media = append(detail.Media, ref)
	}
	return detail, nil
}

func workflowGateSummary(gate workflow.Gate) string {
	var summary strings.Builder
	fmt.Fprintf(&summary, "Review workflow gate %q. Allow to approve or deny to request changes.\nInput artifacts (%d)", gate.NodeID, len(gate.Inputs))
	for i, in := range gate.Inputs {
		line := fmt.Sprintf("\n%q.%q (attempt %d) -> %q (%q, %d bytes, SHA-256 %s)",
			in.NodeID, in.OutputPort, in.AttemptNo, in.InputPort, in.TypeID, in.Bytes, in.SHA256)
		remaining := fmt.Sprintf("\n%d more artifacts", len(gate.Inputs)-i)
		if summary.Len()+len(line)+len(remaining) > interactionTextLimit {
			summary.WriteString(remaining)
			break
		}
		summary.WriteString(line)
	}
	return summary.String()
}
