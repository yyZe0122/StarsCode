package core

import (
	"errors"
	"reflect"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Only WorkflowStart supplies a reference. A successor identifies either
// this Core's preceding run or a durable decision on the frozen instance.
type workflowTurn struct {
	ref           workflow.Ref
	seed          *localipc.SeedAttachment
	noMediaOutput bool
	previousRunID string
	control       *workflow.Control
	controlInput  string
	attempt       workflow.Attempt
	graph         *workflow.ExecutionGraph
	digest        string
	profiles      map[driver.ProfileRef]agentprofile.ProfileV1
}

func (c *Core) WorkflowStart(params localipc.WorkflowStartParams) (localipc.StartTurnResult, error) {
	return c.startTurn(localipc.StartTurnParams{Workspace: params.Workspace, Input: params.Input, VideoInput: params.VideoInput},
		&workflowTurn{ref: params.Ref, seed: params.SeedAttachment, noMediaOutput: !params.MediaOutput})
}

// The frozen graph permits at most one non-text output per node. Only
// the initial supervisor admission binds the user's upload to that port.
func (wf *workflowTurn) seedModality() (string, error) {
	star, _ := wf.graph.Node(wf.graph.StarID())
	for _, port := range star.Outputs {
		if port.Modality == agentprofile.Text {
			continue
		}
		if wf.seed == nil || wf.seed.PortID != port.PortID {
			return "", localipc.CommandError("invalid_media")
		}
		return port.Modality, nil
	}
	if wf.seed != nil {
		return "", localipc.CommandError("invalid_media")
	}
	return "", nil
}

func (c *Core) chooseWorkflowRoot(path string, wf *workflowTurn) (rootChoice, error) {
	w, err := c.resolveWorkflow(c.life, path, wf.ref)
	if err != nil {
		if errors.Is(err, driver.ProfileConflict) {
			return rootChoice{}, selectionFailure(err)
		}
		return rootChoice{}, err
	}
	if wf.noMediaOutput {
		for _, n := range w.graph.Nodes {
			if n.Kind == workflow.Planet && slices.ContainsFunc(n.Outputs, func(p workflow.Port) bool { return p.Modality == agentprofile.Image }) {
				return rootChoice{}, localipc.CommandError("unsupported_command")
			}
		}
	}
	if c.bindInteractions == nil && slices.ContainsFunc(w.graph.Nodes, func(n workflow.Node) bool { return n.Kind == workflow.HumanGate }) {
		return rootChoice{}, selectionFailure(driver.ApprovalUnavailable)
	}
	snapshot, err := c.loadSnapshot()
	if err != nil {
		return rootChoice{}, err
	}
	star := *w.star.ProfileRef
	root, err := c.chooseProfileRoot(snapshot, w.workspace, star, *w.profiles[star], localipc.StartTurnParams{}, &w.star)
	if err != nil {
		return rootChoice{}, err
	}
	for _, n := range w.graph.Nodes {
		if n.Kind != workflow.Planet {
			continue
		}
		ref := *n.ProfileRef
		if _, err := c.preflightPlanet(snapshot, root, w.workspace, n, *w.profiles[ref]); err != nil {
			var code localipc.CommandError
			if errors.As(err, &code) {
				return rootChoice{}, err
			}
			return rootChoice{}, selectionFailure(err)
		}
	}
	// Derive both representations from the exact same successful resolution.
	// No per-profile store participates in workflow execution.
	profiles := make(map[driver.ProfileRef]agentprofile.ProfileV1, len(w.profiles))
	for ref, p := range w.profiles {
		profiles[ref] = *p
	}
	graph, err := workflow.NewExecutionGraph(w.graph, profiles)
	if err != nil {
		return rootChoice{}, workflowFailure(err)
	}
	digest, err := c.workflowSnapshots.Freeze(wf.ref, w.graph, profiles)
	if err != nil {
		return rootChoice{}, errStorage
	}
	wf.graph, wf.digest, wf.profiles = &graph, digest, profiles
	root.spec.WorkflowStar = true
	return root, nil
}

func (c *Core) canResumeWorkflow(s *treeState, previousRunID string) bool {
	return s.workflow != nil && s.instance == c.instance && s.active == "" && s.lastRun == previousRunID &&
		!s.workflow.Completed && !s.workflow.Terminated && s.workflow.NeedsDecision == nil
}

// Check at lease acquisition and again after the Native session lookup.
func (c *Core) checkWorkflowResume(s *treeState, wf *workflowTurn) error {
	if wf == nil {
		if s.workflow != nil {
			return selectionFailure(driver.BindingMismatch)
		}
		return nil
	}
	if wf.control != nil {
		if s.workflow == nil {
			return errNotFound
		}
		attempt, err := s.workflow.ControlAttempt(*wf.control)
		if err != nil {
			return errWorkflowDecisionConflict
		}
		if err := s.checkWorkflowControlModel(*wf.control); err != nil {
			return selectionFailure(err)
		}
		wf.attempt = attempt
		return nil
	}
	if !c.canResumeWorkflow(s, wf.previousRunID) {
		return localipc.CommandError("workflow_conflict")
	}
	return nil
}

func (c *Core) resumeWorkflowRoot(s *treeState, previous driver.Selection, wf *workflowTurn) (rootChoice, error) {
	w, profiles, err := c.workflowSnapshots.Read(s.workflowRef, s.workflowDigest)
	if err != nil {
		return rootChoice{}, errStorage
	}
	graph, err := workflow.NewExecutionGraph(w, profiles)
	if err != nil || !reflect.DeepEqual(graph, s.workflow.Graph) {
		return rootChoice{}, errStorage
	}
	if c.bindInteractions == nil && slices.ContainsFunc(graph.Nodes, func(n workflow.Node) bool { return n.Kind == workflow.HumanGate }) {
		return rootChoice{}, selectionFailure(driver.ApprovalUnavailable)
	}
	// Only the current admission can override the original Native model.
	// Keep the session, permission ceiling and prior usage on the same binding.
	previous.Model, previous.Provider = s.firstRoot.Model, s.firstRoot.Provider
	if a := wf.control; a != nil && a.NodeID == graph.StarID() && a.Model != "" {
		previous.Model = a.Model
		previous.Provider, _, _ = driver.SplitModelRef(a.Model)
	}
	p := profiles[s.rootProfile.Ref]
	root, err := c.admitExistingProfile(s, localipc.StartTurnParams{}, previous, s.limits, false, p)
	if err != nil {
		return rootChoice{}, err
	}
	if !root.adapter.caps.HostTasks || root.spec.Selection.Permission&driver.Task == 0 {
		return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
	}
	if a := wf.control; a != nil && a.NodeID != "" {
		if node, _ := graph.Node(a.NodeID); node.Kind == workflow.Planet {
			if err := c.checkWorkflowPlanet(s, root, node, profiles[*node.ProfileRef], a.Model); err != nil {
				return rootChoice{}, err
			}
		}
	}
	wf.profiles = profiles
	root.spec.WorkflowStar = true
	return root, nil
}

func (wf *workflowTurn) bindStart(r *turn, row *startRecord) error {
	s := r.tree.state
	var attempt workflow.Attempt
	if s.workflow == nil {
		row.WorkflowVersion, row.WorkflowRef = workflowVersion, wf.ref
		row.WorkflowGraph, row.WorkflowDigest = wf.graph, wf.digest
		if wf.seed != nil {
			row.SeedPortID = wf.seed.PortID
		}
		attempt = workflow.Attempt{NodeID: wf.graph.StarID(), AttemptNo: 1}
	} else if wf.control != nil {
		row.WorkflowControl, attempt = wf.control, wf.attempt
	} else {
		var err error
		attempt, err = s.workflow.NextAttempt(s.workflow.Graph.StarID())
		if err != nil {
			return workflowFailure(err)
		}
	}
	call := ParentRef{TreeID: r.tree.id, RunID: r.id, TaskID: r.tree.id, Seq: s.view.Seq + 1}
	row.WorkflowAttempt = recordWorkflowAttempt(call, attempt)
	r.workflowProfiles = wf.profiles
	return nil
}

func (r *turn) workflowProfile(ref driver.ProfileRef) (*agentprofile.ProfileV1, error) {
	p, ok := r.workflowProfiles[ref]
	if !ok {
		return nil, errStorage
	}
	p.PermissionCeiling = slices.Clone(p.PermissionCeiling)
	p.InputModalities = slices.Clone(p.InputModalities)
	p.OutputModalities = slices.Clone(p.OutputModalities)
	return &p, nil
}

func (c *Core) continueWorkflow(r *turn) {
	// The ordinary start path reports admission failures to diagnostics.
	// A failed successor is never retried by a reader or a future Core.
	_, _ = c.startTurn(localipc.StartTurnParams{Workspace: r.workspace, SessionID: &r.tree.id},
		&workflowTurn{previousRunID: r.id})
}
