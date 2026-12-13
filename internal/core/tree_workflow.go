package core

import (
	"errors"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	workflowVersion           = 1
	workflowSeeded            = "workflow.seeded"
	workflowReworked          = "workflow.reworked"
	workflowCompleteRequested = "workflow.complete_requested"
	workflowTerminated        = "workflow.terminated"
)

type workflowCallRecord struct {
	TreeID string `json:"tree_id"`
	RunID  string `json:"run_id"`
	TaskID string `json:"task_id"`
	Seq    int64  `json:"admission_seq"`
}

func recordWorkflowCall(call ParentRef) workflowCallRecord {
	return workflowCallRecord(call)
}

func (r *workflowCallRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"tree_id": &r.TreeID, "run_id": &r.RunID, "task_id": &r.TaskID, "admission_seq": &r.Seq,
	}, nil)
}

type workflowAttemptRecord struct {
	Call workflowCallRecord `json:"call"`
	workflow.Attempt
}

func recordWorkflowAttempt(call ParentRef, a workflow.Attempt) *workflowAttemptRecord {
	return &workflowAttemptRecord{Call: recordWorkflowCall(call), Attempt: a}
}

func (r *workflowAttemptRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{
		"call": &r.Call, "workflow_node_id": &r.NodeID, "attempt_no": &r.AttemptNo,
	}, map[string]any{"inputs": &r.Inputs})
}

type workflowSeedRecord struct {
	Root    workflowCallRecord `json:"root"`
	Outputs []workflow.Output  `json:"outputs"`
}

type workflowReworkRecord struct {
	Root      workflowCallRecord `json:"root"`
	EdgeID    string             `json:"edge_id"`
	ReviewSeq int64              `json:"review_seq"`
}

type workflowCompleteRecord struct {
	Root workflowCallRecord `json:"root"`
}

func workflowProfileRecord(p workflow.ExecutionProfile) profileRecord {
	return profileRecord{p.Ref, p.Kind, p.Role, p.Mode, p.PermissionCeiling, p.Worktree}
}

func (row startRecord) hasWorkflowHeader() bool {
	return row.WorkflowVersion != 0 || row.WorkflowRef != (workflow.Ref{}) || row.WorkflowDigest != "" || row.WorkflowGraph != nil
}

func (s *treeState) projectWorkflowStart(seq int64, row startRecord) (*workflow.Runtime, error) {
	r := s.workflow
	if row.hasWorkflowHeader() {
		if seq != 1 || !idPattern.MatchString(s.view.TreeID) || row.WorkflowVersion != workflowVersion || !row.WorkflowRef.Valid() ||
			!driver.ValidProfileRevision(row.WorkflowDigest) || row.WorkflowGraph == nil {
			return nil, errors.New("invalid initial workflow header")
		}
		var err error
		r, err = workflow.NewRuntime(s.view.TreeID, *row.WorkflowGraph)
		if err != nil {
			return nil, err
		}
	}
	a := row.WorkflowAttempt
	if r == nil && a == nil && row.WorkflowControl == nil {
		return nil, nil
	}
	if r == nil || a == nil ||
		row.Handoff != nil || row.InteractionVersion != interactionVersion || row.InputVersion != inputVersion ||
		row.Selection.Permission&driver.Task == 0 || row.Profile != workflowProfileRecord(r.Graph.Profile(r.Graph.StarID())) {
		return nil, errors.New("invalid workflow root admission")
	}
	if row.WorkflowControl != nil {
		return r.StartControlled(seq, row.RunID, a.Attempt, *row.WorkflowControl)
	}
	return r.Start(seq, row.RunID, a.Attempt)
}

func (s *treeState) workflowRootReady(root workflowCallRecord) bool {
	call := s.calls[s.view.TreeID]
	return s.workflow != nil && ParentRef(root) == s.workflow.Root && call.state == running &&
		call.cancelReason == "" && s.rulesReady(s.view.TreeID)
}

func sameWorkflowDecision(a, b *workflow.Decision) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// A planet's reply can itself be the artifact. Keep the lifecycle, accounting
// and supervisor's public reply, without streaming private tool arguments,
// results or fragments of a structured publication into history or snapshots.
func (s *treeState) workflowEvent(e driver.Event) driver.Event {
	switch {
	case e.Type == "task_start":
		e.Tool, e.Purpose = "", "" // Text is the role checked by the scheduler.
	case e.Type == "task_end":
		e.Tool, e.Purpose, e.Text = "", "", string(e.State)
	case strings.HasPrefix(e.Type, "tool_") || e.Tool != "" || s.outputTaskID(e) != s.view.TreeID:
		e.Text, e.Purpose = "", ""
	}
	return e
}

// The regular tree checks run first. The same physical row then either changes
// the workflow or advances only its head. Neither path mutates the live graph.
func (s *treeState) projectWorkflow(seq int64, record any) (*workflow.Runtime, error) {
	r := s.workflow
	switch row := record.(type) {
	case startRecord:
		return s.projectWorkflowStart(seq, row)
	case taskAdmissionRecord:
		a := row.WorkflowAttempt
		if r == nil && a == nil {
			return nil, nil
		}
		root := workflowCallRecord{s.view.TreeID, row.RunID, row.ParentID, row.ParentSeq}
		if !s.workflowRootReady(root) || a == nil || a.Call != (workflowCallRecord{s.view.TreeID, row.RunID, row.TaskID, seq}) ||
			row.Profile != workflowProfileRecord(r.Graph.Profile(a.NodeID)) {
			return nil, errors.New("invalid workflow child admission")
		}
		if model := r.NextOverride(a.NodeID).Model; model != "" && model != row.Selection.Model {
			return nil, driver.BindingMismatch
		}
		if err := s.checkWorkflowInputMedia(a.Inputs, row.Media); err != nil {
			return nil, err
		}
		if row.Selection.Driver != driver.NativeID {
			node, _ := r.Graph.Node(a.NodeID)
			need, _ := node.MediaRequirements() // already validated by the frozen graph
			if need.Output != "" {
				return nil, driver.ModalityUnsupported
			}
		}
		return r.Admit(seq, ParentRef(root), row.TaskID, a.Attempt)
	case workflowTerminatedRecord:
		if r == nil || s.active != "" {
			return nil, workflow.ErrConflict
		}
		return r.Terminate(seq, row.Control)
	case workflowSeedRecord:
		if !s.workflowRootReady(row.Root) {
			return nil, driver.TaskParentMismatch
		}
		if err := s.checkWorkflowPublication(r.Graph.StarID(), row.Outputs, s.seedMedia); err != nil {
			return nil, err
		}
		return r.Seed(seq, ParentRef(row.Root), row.Outputs)
	case workflowReworkRecord:
		if !s.workflowRootReady(row.Root) {
			return nil, driver.TaskParentMismatch
		}
		return r.Rework(seq, ParentRef(row.Root), row.EdgeID, row.ReviewSeq)
	case workflowCompleteRecord:
		if !s.workflowRootReady(row.Root) {
			return nil, driver.TaskParentMismatch
		}
		return r.Complete(seq, ParentRef(row.Root))
	case outputRecord:
		e := row.Event
		if (row.Outputs != nil || row.Review != "" || row.Media != nil) && (r == nil || e.Type != "task_end" || e.State != driver.TaskCompleted) {
			return nil, errors.New("unexpected workflow publication")
		}
		if r != nil && e.Type == "task_end" {
			if e.State == driver.TaskCompleted {
				if !s.rulesReady(e.TaskID) {
					return nil, errors.New("workflow result requires confirmed rules")
				}
				if err := s.checkWorkflowPublication(r.InFlight, row.Outputs, row.Media); err != nil {
					return nil, err
				}
			}
			child := ParentRef{TreeID: r.TreeID, RunID: row.RunID, TaskID: e.TaskID, Seq: *row.AdmissionSeq}
			return r.End(seq, child, string(e.State), row.Outputs, row.Review)
		}
	case taskStateRecord:
		// A child can fail or be cancelled before it records task_start.
		if r != nil && (row.State == failed || row.State == cancelled) {
			child := ParentRef{TreeID: r.TreeID, RunID: row.RunID, TaskID: row.TaskID, Seq: row.Seq}
			return r.End(seq, child, row.State, nil, "")
		}
	case taskCancelRecord:
		if r != nil {
			return r.Cancel(seq, ParentRef{TreeID: r.TreeID, RunID: row.RunID, TaskID: row.TaskID, Seq: row.Seq})
		}
	case interactionRequestRecord:
		if row.Gate != nil {
			root := workflowCallRecord{s.view.TreeID, row.RunID, row.TaskID, s.calls[row.TaskID].seq}
			if !s.workflowRootReady(root) || row.Kind != localipc.ApprovalKind || *row.Effects != 0 {
				return nil, errors.New("invalid workflow gate request")
			}
			return r.RequestGate(seq, ParentRef(root), row.ID, *row.Gate)
		}
	case interactionAnswerRecord:
		if r != nil && r.Nodes[r.InFlight].Status == workflow.NodeWaiting {
			// The ordinary ledger already matched this answer to the exact
			// pending request, including its lineage and approval kind.
			if row.Kind != localipc.ApprovalKind || row.ID != r.Nodes[r.InFlight].InteractionID {
				return nil, errors.New("workflow gate does not match the pending approval")
			}
			root := ParentRef{TreeID: r.TreeID, RunID: row.RunID, TaskID: row.TaskID, Seq: s.calls[row.TaskID].seq}
			return r.AnswerGate(seq, root, row.ID, *row.Decision)
		}
	case finishRecord:
		if r != nil {
			if row.WorkflowResolution != nil {
				return r.ResolveRun(seq, s.instance, row.RunID, row.State, *row.WorkflowResolution)
			}
			return r.Finish(seq, row.RunID, row.State)
		}
		if row.NeedsDecision != nil || row.WorkflowResolution != nil {
			return nil, errors.New("unexpected workflow decision")
		}
	}
	if r == nil {
		return nil, nil
	}
	return r.Advance(seq)
}
