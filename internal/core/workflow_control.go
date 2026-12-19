package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const errWorkflowDecisionConflict = localipc.CommandError("workflow_decision_conflict")

func (c *Core) WorkflowDecide(p localipc.WorkflowDecideParams) error {
	return commandHost{c, c.life}.WorkflowDecide(p)
}

func (h commandHost) WorkflowDecide(p localipc.WorkflowDecideParams) error {
	c := h.Core
	a := p.Args
	control := workflow.Control{
		PendingID: p.PendingID, ExpectedStateSeq: p.ExpectedStateSeq, Action: p.Action,
		NodeID: a.NodeID, EdgeID: a.EdgeID, ReviewSeq: a.ReviewSeq,
		MaxTotalAttempts: a.MaxTotalAttempts, MaxRetries: a.MaxRetries, MaxReworks: a.MaxReworks, Model: a.Model,
	}
	if a.Input != "" {
		if len(a.Input) > workflow.MaxPublicationBytes || !utf8.ValidString(a.Input) || strings.TrimSpace(a.Input) == "" {
			return localipc.CommandError("invalid_input")
		}
		control.InputSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(a.Input)))
		control.InputBytes = len(a.Input)
	}
	if p.Action == "terminate" {
		return c.commitWorkflowEnd(h.command, p.Workspace, p.TreeID, workflowTerminatedRecord{Control: control})
	}
	// A decision starts a new run under the deciding connection's grant.
	_, err := c.startTurnWithSteers(h.command, localipc.StartTurnParams{Workspace: p.Workspace, SessionID: &p.TreeID, PromptLanguage: p.PromptLanguage},
		&workflowTurn{access: profileAccess{noCandidates: p.NoProfileCandidates, noAntigravity: true}, control: &control, controlInput: a.Input}, nil)
	return workflowControlResult(err)
}

func workflowControlResult(err error) error {
	switch {
	case errors.Is(err, errRunBusy), errors.Is(err, errRunUnresolved):
		return errWorkflowDecisionConflict
	case errors.Is(err, errWorkspaceMismatch), errors.Is(err, errUnsupportedTree):
		return errNotFound
	case err == context.Canceled:
		return errClosing
	}
	return err
}

func (c *Core) WorkflowResolveRun(p localipc.WorkflowResolveRunParams) error {
	return commandHost{c, c.life}.WorkflowResolveRun(p)
}

func (h commandHost) WorkflowResolveRun(p localipc.WorkflowResolveRunParams) error {
	c := h.Core
	return c.commitWorkflowEnd(h.command, p.Workspace, p.TreeID, finishRecord{
		RunID: p.RunID, State: p.State, WorkflowResolution: &workflow.Resolution{
			PendingID: p.PendingID, ExpectedStateSeq: p.ExpectedStateSeq, Confirmed: p.Confirmed, Terminate: p.Terminate,
		},
	})
}

// Neither terminal command acquires a run lease or opens an execution backend.
// Recheck the confirmed head under the same lock as the single append.
func (c *Core) commitWorkflowEnd(command context.Context, workspace, treeID string, row any) error {
	err := c.withSessionTree(workspace, treeID, false, func(t *turnTree, w sessionWorkspace) error {
		if s := t.state; s != nil && s.view.Seq != 0 && !w.matches(s.workspace, s.workspaceID) {
			return errNotFound
		}
		if t.problem != nil {
			return t.problem
		}
		s, err := c.syncTree(c.life, t, w.matches)
		if err != nil {
			return err
		}
		if s.archivedAt != "" {
			return errSessionArchived
		}
		if s.workflow == nil {
			return errNotFound
		}
		if s.rootEvidence().Identity == "" {
			return errBindingMissing
		}
		typ := workflowTerminated
		if finish, ok := row.(finishRecord); ok {
			if s.instance == c.instance || s.active != finish.RunID {
				return errWorkflowDecisionConflict
			}
			typ = runFinished
		}
		if _, err := s.projectWorkflow(s.view.Seq+1, row); err != nil {
			return errWorkflowDecisionConflict
		}
		snapshot, _ := c.preflightSnapshot()
		if snapshot == nil {
			return localipc.CommandError("config_error")
		}
		if err := c.verifyRoot(snapshot, s); err != nil {
			return err
		}
		return c.commit(localipc.WithCommand(c.life, command), t, typ, row)
	})
	return workflowControlResult(err)
}

// A private input is never addressed by a user-declared port.
func workflowControlInput(treeID, nodeID string, attempt int, digest string, size int) session.TreeArtifactRef {
	return session.TreeArtifactRef{
		TreeID: treeID, NodeID: nodeID, AttemptNo: attempt,
		ControlInput: true, SHA256: digest, Bytes: size,
	}
}
