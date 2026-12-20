package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// RunID is the supervisor waiting for this approval. The producer can
// belong to a different run and is resolved only from the pinned input.
type WorkflowGateParams struct {
	Workspace  string
	TreeID     string
	RunID      string
	GateID     string
	ApprovalID string
}

type WorkflowGatePreviewParams struct {
	WorkflowGateParams
	Input workflow.Input // exact version from the waiting gate's WorkflowView
	Diff  CheckpointDiffQuery
}

type WorkflowGatePreview struct {
	Text *string // nil for media, which retains its own read authorization
	Diff CheckpointDiff
}

type WorkflowGateAnswerParams struct {
	WorkflowGateParams
	Decision driver.ApprovalDecision
	Feedback string
}

type workflowFeedbackStore interface {
	StageWorkflowFeedback(context.Context, string, int64, string) (func() error, error)
	ReadWorkflowFeedback(context.Context, string, int64) (string, error)
}

func (c *Core) withWorkflowGate(p WorkflowGateParams, answering bool, visit func(*scheduledCall, *interactionWait) error) error {
	match := localipc.InteractionParams{TreeID: p.TreeID, TaskID: p.TreeID, Kind: localipc.ApprovalKind, ID: p.ApprovalID}
	return c.withPendingInteraction(match, answering, func(call *scheduledCall, wait *interactionWait) error {
		s := call.run.tree.state
		r := s.workflow
		if r == nil || r.Root != call.ref || r.Root.RunID != p.RunID || r.InFlight != p.GateID ||
			r.Nodes[p.GateID].Status != workflow.NodeWaiting || r.Nodes[p.GateID].InteractionID != p.ApprovalID {
			return errInteractionNotPending
		}
		_, info, id, err := resolveWorkspace(p.Workspace)
		if err != nil || !(sessionWorkspace{info, id}).matches(s.workspace, s.workspaceID) {
			return errNotFound
		}
		return visit(call, wait)
	})
}

// ReadWorkflowGatePreview never accepts a path, checkpoint key or free-form
// artifact reference. Hold the same tree lock as the answer through the read.
func (c *Core) ReadWorkflowGatePreview(ctx context.Context, p WorkflowGatePreviewParams) (WorkflowGatePreview, error) {
	var out WorkflowGatePreview
	err := c.withWorkflowGate(p.WorkflowGateParams, false, func(call *scheduledCall, wait *interactionWait) error {
		s := call.run.tree.state
		if !slices.Contains(s.workflow.Nodes[p.GateID].Inputs, p.Input) {
			return errNotFound
		}
		inputs, err := c.readWorkflowInputs(ctx, p.TreeID, []workflow.Input{p.Input})
		if err != nil {
			return err
		}
		if p.Input.Modality == agentprofile.Text {
			out.Text = &inputs[0].Text
		}
		out.Diff, err = c.workflowGateDiff(ctx, s, p.Input, p.Diff)
		if err != nil {
			return err
		}
		// Cancellation and the tool deadline can advance during Git I/O
		// even though a competing answer cannot acquire the tree lock.
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.interactionAllowedLocked(call, time.Now()) {
			return errInteractionNotPending
		}
		return ctx.Err()
	})
	if err != nil {
		return WorkflowGatePreview{}, err
	}
	return out, nil
}

func (c *Core) workflowGateDiff(ctx context.Context, s *treeState, in workflow.Input, q CheckpointDiffQuery) (CheckpointDiff, error) {
	unavailable := func() (CheckpointDiff, error) {
		if q != (CheckpointDiffQuery{}) {
			return CheckpointDiff{}, errDiffStale
		}
		return CheckpointDiff{Kind: session.CheckpointUnavailable}, nil
	}
	r := s.workflow
	if c.ephemeral || in.NodeID == r.Graph.StarID() {
		return unavailable()
	}
	producer := r.Nodes[in.NodeID]
	if !producer.Valid || producer.OutputAttemptNo != in.AttemptNo || producer.AttemptNo != in.AttemptNo {
		return CheckpointDiff{}, errNotFound
	}
	key := session.CheckpointKey{
		TreeID: r.TreeID, RunID: producer.RunID, StartSeq: r.RunStartSeq(producer.RunID),
		NodeID: in.NodeID, AttemptNo: in.AttemptNo,
	}
	workspace, id := s.workspace, s.workspaceID
	if ownerID := s.nodes[producer.TaskID].worktreeOwner; ownerID != "" {
		owner := s.nodes[ownerID]
		path, err := c.verifyRetainedWorktree(ctx, owner)
		if err != nil {
			return CheckpointDiff{}, errNotFound
		}
		workspace, id = path, owner.retained.DirectoryID
	}
	m, err := c.checkpointStore().Load(key)
	if errors.Is(err, session.ErrCheckpointUnavailable) {
		return unavailable()
	}
	if err != nil || m.WorkspaceID != id || !sameWorktreePath(m.Workspace, workspace) {
		return CheckpointDiff{}, errNotFound
	}
	if m.Status != session.CheckpointReady {
		return unavailable()
	}
	diff, err := c.ComputeTurnDiff(ctx, workspace, key, q)
	if errors.Is(err, session.ErrCheckpointUnavailable) {
		return unavailable()
	}
	return diff, err
}

// AnswerWorkflowGate stages only the private feedback. The ledger and
// waiting supervisor receive exactly the ordinary approval decision.
func (c *Core) AnswerWorkflowGate(p WorkflowGateAnswerParams) error {
	return c.answerWorkflowGate(c.life, p)
}

func (c *Core) answerWorkflowGate(command context.Context, p WorkflowGateAnswerParams) (resultErr error) {
	var ref driver.ParentRef
	defer func() {
		c.recordInteractionDiagnostic(diagnostics.InteractionAnswer, ref, turnDiagnosticResult(resultErr))
	}()
	return c.withWorkflowGate(p.WorkflowGateParams, true, func(call *scheduledCall, wait *interactionWait) error {
		ref = call.ref
		if !validDecision(p.Decision) {
			return localipc.CommandError("invalid_decision")
		}
		t := call.run.tree
		var discard func() error
		var preserve bool
		if p.Feedback != "" {
			if p.Decision != driver.Deny || !validInteractionText(p.Feedback, session.MaxWorkflowFeedbackBytes) ||
				strings.TrimSpace(p.Feedback) == "" || c.shouldWithholdInput(p.Feedback) {
				return localipc.CommandError("invalid_answer")
			}
			log, ok := c.log.(workflowFeedbackStore)
			if !ok {
				return errStorage
			}
			var err error
			discard, err = log.StageWorkflowFeedback(call.ctx, ref.TreeID, t.state.view.Seq+1, p.Feedback)
			defer func() {
				if !preserve && discard != nil && discard() != nil {
					c.stopTree(t, errStorage)
				}
			}()
			if err != nil {
				return errStorage
			}
		}
		row := interactionAnswerRecord{
			interactionRecord: interactionRecord{
				RunID: ref.RunID, TaskID: ref.TaskID, Kind: localipc.ApprovalKind, ID: p.ApprovalID, Lineage: wait.detail.Lineage,
			},
			Decision: &p.Decision,
		}
		c.mu.Lock()
		allowed := c.interactionAllowedLocked(call, time.Now())
		c.mu.Unlock()
		if !allowed {
			return errInteractionNotPending
		}
		var err error
		preserve, err = c.commitTreeRecord(localipc.WithCommand(call.ctx, command), t, interactionAnswered, row, func(event session.TreeEvent) (session.TreeEvent, error) {
			return c.confirmTreeEvent(call.cleanup, t, event)
		})
		if err != nil {
			if callAppendCanceled(call.ctx, err) {
				return errInteractionNotPending
			}
			return err
		}
		wait.answers, wait.detail = []string{string(p.Decision)}, localipc.InteractionDetail{}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.interactionAllowedLocked(call, time.Now()) {
			c.ready = append(c.ready, slotGrant{call, wait.ready})
			c.grantSlotsLocked()
		}
		return nil
	})
}
