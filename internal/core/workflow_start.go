package core

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Only WorkflowStart supplies a reference. A successor identifies either
// this Core's preceding run or a durable decision on the frozen instance.
type workflowTurn struct {
	access        profileAccess
	ref           workflow.Ref
	mainModel     string
	seed          *localipc.SeedAttachment
	noMediaOutput bool
	previousRunID string
	admissionOnly bool // automatic claim, still known to be before backend session binding
	control       *workflow.Control
	controlInput  string
	attempt       workflow.Attempt
	graph         *workflow.ExecutionGraph
	models        []workflowPlanetModel
	amendment     *workflowPlanetModel
	digest        string
	profiles      map[driver.ProfileRef]agentprofile.ProfileV1
}

func (c *Core) WorkflowStart(params localipc.WorkflowStartParams) (localipc.StartTurnResult, error) {
	return c.startTurn(localipc.StartTurnParams{Workspace: params.Workspace, Input: params.Input, VideoInput: params.VideoInput},
		&workflowTurn{access: profileAccess{noCandidates: params.NoProfileCandidates, noAntigravity: true},
			ref: params.Ref, mainModel: params.MainModel, seed: params.SeedAttachment, noMediaOutput: !params.MediaOutput})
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

func (c *Core) chooseWorkflowRoot(path string, wf *workflowTurn) (_ rootChoice, resultErr error) {
	w, err := c.resolveWorkflow(c.life, path, wf.ref, wf.mainModel)
	if err != nil {
		if errors.Is(err, driver.ProfileConflict) {
			return rootChoice{}, selectionFailure(err)
		}
		return rootChoice{}, err
	}
	if err := w.checkAccess(wf.access); err != nil {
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
	star := *w.star.ProfileRef
	var base rootCandidate
	var picks map[string]*profileCandidate
	snapshot, err := c.acquireSnapshot(func(snapshot *providerconfig.Snapshot) error {
		base, err = c.profileRootCandidate(snapshot, w.workspace, star, *w.profiles[star], &w.star)
		if err != nil {
			return err
		}
		if err := c.checkRootModel(snapshot, localipc.StartTurnParams{}, base, false); err != nil {
			return err
		}
		picks = make(map[string]*profileCandidate)
		for _, n := range w.graph.Nodes {
			if n.Kind != workflow.Planet {
				continue
			}
			p := *w.profiles[*n.ProfileRef]
			pick, _, err := c.firstProfileCandidate(snapshot, w.workspace, p, base.selection.Model, n.Model)
			if err != nil {
				return selectionFailure(err)
			}
			picks[n.NodeID] = pick
			if err := checkLocalModel(snapshot, pick.selection(p)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return rootChoice{}, err
	}
	defer func() {
		if resultErr != nil {
			c.releaseSnapshot(snapshot)
		}
	}()
	if base.candidate == nil {
		base, err = c.profileRootCandidate(snapshot, w.workspace, star, *w.profiles[star], &w.star)
		if err != nil {
			return rootChoice{}, err
		}
	}
	root, err := c.admitRoot(snapshot, localipc.StartTurnParams{}, w.workspace, base, false)
	if err != nil {
		return rootChoice{}, err
	}
	var models []workflowPlanetModel
	for _, n := range w.graph.Nodes {
		if n.Kind != workflow.Planet {
			continue
		}
		p := w.profiles[*n.ProfileRef]
		choice, _, err := c.preflightPlanet(snapshot, root, w.workspace, n, *p, picks[n.NodeID])
		if err != nil {
			var code localipc.CommandError
			if errors.As(err, &code) {
				return rootChoice{}, err
			}
			return rootChoice{}, selectionFailure(err)
		}
		models = append(models, planetModel(n.NodeID, choice))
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
	wf.graph, wf.digest, wf.profiles, wf.models = &graph, digest, profiles, models
	root.spec.WorkflowStar = true
	return root, nil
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
	if !s.canResumeWorkflow(c.instance, wf.previousRunID) {
		return localipc.CommandError("workflow_conflict")
	}
	return nil
}

func (wf *workflowTurn) rootSelection(s *treeState, previous driver.Selection) driver.Selection {
	// Only the current admission can override the original Native model.
	// Keep the session, permission ceiling and prior usage on the same binding.
	previous.Model, previous.Provider = s.firstRoot.Model, s.firstRoot.Provider
	if a := wf.control; a != nil && a.NodeID == s.workflow.Graph.StarID() && a.Model != "" {
		previous.Model = a.Model
		previous.Provider, _, _ = driver.SplitModelRef(a.Model)
	}
	return previous
}

func (c *Core) resumeWorkflowRoot(snapshot *providerconfig.Snapshot, s *treeState, previous driver.Selection, wf *workflowTurn) (rootChoice, error) {
	w, profiles, err := c.workflowSnapshots.Read(s.workflowRef, s.workflowDigest)
	if err != nil {
		return rootChoice{}, errStorage
	}
	graph, err := workflow.NewExecutionGraph(w, profiles)
	if err != nil || !reflect.DeepEqual(graph, s.workflow.Graph) {
		return rootChoice{}, errStorage
	}
	for _, p := range profiles {
		if err := wf.access.check(p); err != nil {
			return rootChoice{}, err
		}
	}
	for _, m := range s.workflowModels {
		if !m.Binding.Candidate.matches(profiles[graph.Profile(m.NodeID).Ref]) {
			return rootChoice{}, errStorage
		}
	}
	if c.bindInteractions == nil && slices.ContainsFunc(graph.Nodes, func(n workflow.Node) bool { return n.Kind == workflow.HumanGate }) {
		return rootChoice{}, selectionFailure(driver.ApprovalUnavailable)
	}
	previous = wf.rootSelection(s, previous)
	p := profiles[s.rootProfile.Ref]
	root, err := c.admitExistingProfile(snapshot, s, localipc.StartTurnParams{}, previous, s.limits, false, p)
	if err != nil {
		return rootChoice{}, err
	}
	if !root.adapter.caps.HostTasks || root.spec.Selection.Permission&driver.Task == 0 {
		return rootChoice{}, selectionFailure(driver.PermissionUnsupported)
	}
	if a := wf.control; a != nil && a.NodeID != "" {
		if node, _ := graph.Node(a.NodeID); node.Kind == workflow.Planet {
			choice, err := c.checkWorkflowPlanet(s, root, node, profiles[*node.ProfileRef], a.Model)
			if err != nil {
				return rootChoice{}, err
			}
			if a.Model != "" {
				wf.amendment = new(planetModel(node.NodeID, choice))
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
		row.WorkflowGraph, row.WorkflowDigest, row.WorkflowModels = wf.graph, wf.digest, wf.models
		if wf.seed != nil {
			row.SeedPortID = wf.seed.PortID
		}
		attempt = workflow.Attempt{NodeID: wf.graph.StarID(), AttemptNo: 1}
	} else if wf.control != nil {
		row.WorkflowControl, attempt = wf.control, wf.attempt
		row.WorkflowAmendment = wf.amendment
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
	p.Fallbacks = slices.Clone(p.Fallbacks)
	p.InputModalities = slices.Clone(p.InputModalities)
	p.OutputModalities = slices.Clone(p.OutputModalities)
	return &p, nil
}

// Both official supervisors return ConfigError from local launch checks
// (installation, version, credential policy) before binding the session.
// An arbitrary Resume error cannot establish that boundary.
func workflowLaunchRejected(id string, err error) bool {
	return (id == providerconfig.CodexDriver || id == providerconfig.ClaudeDriver) &&
		errors.Is(err, providerconfig.ConfigError) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func (c *Core) continueWorkflow(r *turn) {
	t := r.tree
	next := &workflowTurn{access: r.profileAccess, previousRunID: r.id}
	_, err := c.startTurn(localipc.StartTurnParams{Workspace: r.workspace, SessionID: &t.id}, next)
	if err == nil || !next.admissionOnly {
		return
	}
	code, ok := errors.AsType[localipc.CommandError](err)
	if !ok || !workflow.IsResumeRejection(string(code)) {
		return
	}

	// startTurn released its claim. A different lease or a newer confirmed
	// graph wins, even if the original configuration is still unavailable.
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.problem != nil || t.lease.Load() != nil || !t.state.canResumeWorkflow(c.instance, r.id) {
		return
	}
	s, err := c.syncTree(c.cutoff, t, nil)
	if err == nil && s.canResumeWorkflow(c.instance, r.id) {
		err = c.commit(c.cutoff, t, workflowResumeRejected, workflowResumeRejectedRecord{
			InstanceID: c.instance, RunID: r.id, Reason: string(code),
		})
	}
	if err != nil {
		c.stopTree(t, err)
	}
}
