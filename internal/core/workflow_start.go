package core

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/tools"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// Only WorkflowStart supplies a reference. A successor identifies either
// this Core's preceding run or a durable decision on the frozen instance.
type workflowTurn struct {
	access        profileAccess
	ref           workflow.Ref
	mainModel     string
	intents       []localipc.WorkflowPermissionIntent
	share         bool
	reviewSharing bool
	accepted      string
	permissions   *workflowPermissions
	seed          *localipc.SeedAttachment
	noMediaOutput bool
	previousRunID string
	admissionOnly bool // automatic claim, still known to precede delivery of the turn
	control       *workflow.Control
	controlInput  string
	attempt       workflow.Attempt
	graph         *workflow.ExecutionGraph
	models        []workflowPlanetModel
	amendment     *workflowPlanetModel
	digest        string
	profiles      map[driver.ProfileRef]agentprofile.ProfileV1
	// Only the initial launch supplies this. Successors use the frozen root.
	strictAcceptance bool
}

func (c *Core) WorkflowStart(params localipc.WorkflowStartParams) (localipc.StartTurnResult, error) {
	return commandHost{c, c.life}.WorkflowStart(params)
}

func (h commandHost) WorkflowStart(params localipc.WorkflowStartParams) (localipc.StartTurnResult, error) {
	c := h.Core
	return c.startTurnWithSteers(h.command, localipc.StartTurnParams{Workspace: params.Workspace, Input: params.Input, VideoInput: params.VideoInput, PromptLanguage: params.PromptLanguage},
		&workflowTurn{access: profileAccess{noCandidates: params.NoProfileCandidates, noAntigravity: true},
			intents: params.PermissionIntents, share: params.ShareTaskReports, reviewSharing: params.ReviewSharing, accepted: params.AcceptedPermissionDigest,
			strictAcceptance: params.StrictAcceptance,
			ref:              params.Ref, mainModel: params.MainModel, seed: params.SeedAttachment, noMediaOutput: !params.MediaOutput}, nil)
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

func (c *Core) chooseWorkflowRoot(path string, wf *workflowTurn, lang promptlang.Language) (_ []rootChoice, resultErr error) {
	w, err := c.resolveWorkflow(c.life, path, wf.ref, wf.mainModel)
	if err != nil {
		if errors.Is(err, driver.ProfileConflict) {
			return nil, selectionFailure(err)
		}
		return nil, err
	}
	w.promptLanguage = lang
	if err := w.setPermissions(wf.intents, wf.share, wf.reviewSharing); err != nil {
		return nil, err
	}
	if err := w.checkAccess(wf.access); err != nil {
		return nil, err
	}
	if wf.noMediaOutput {
		for _, n := range w.graph.Nodes {
			if n.Kind == workflow.Planet && slices.ContainsFunc(n.Outputs, func(p workflow.Port) bool { return p.Modality == agentprofile.Image }) {
				return nil, localipc.CommandError("unsupported_command")
			}
		}
	}
	if c.bindInteractions == nil && slices.ContainsFunc(w.graph.Nodes, func(n workflow.Node) bool { return n.Kind == workflow.HumanGate }) {
		return nil, selectionFailure(driver.ApprovalUnavailable)
	}
	star := *w.star.ProfileRef
	snapshot, err := c.acquireSnapshot(func(snapshot *providerconfig.Snapshot) error {
		return c.checkProfileRootModel(snapshot, w.workspace, star, *w.profiles[star], localipc.StartTurnParams{PromptLanguage: lang}, &w)
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			c.releaseSnapshot(snapshot)
		}
	}()
	// Host templates also contribute identifiers to model-visible state pages.
	if w.graph.ContainsID(c.shouldWithholdInput) {
		return nil, localipc.CommandError("workflow_invalid")
	}
	roots, _, err := c.workflowRoots(c.life, snapshot, w)
	if err != nil {
		return nil, err
	}
	graph, profiles, err := w.execution(roots[0])
	if err != nil {
		return nil, err
	}
	if err := roots[0].grants.accept(wf.accepted); err != nil {
		return nil, err
	}
	// The unshared template preview is a drift check, not a new grant.
	// Keep the original automatic choices and resume policy in this case.
	if w.reviewOnly {
		for i := range roots {
			roots[i].grants = nil
		}
	}
	wf.permissions = roots[0].grants
	digest, err := c.workflowSnapshots.Freeze(wf.ref, w.graph, profiles)
	if err != nil {
		return nil, errStorage
	}
	wf.graph, wf.digest, wf.profiles = &graph, digest, profiles
	return roots, nil
}

// Execution copies never participate in either frozen representation.
func (w resolvedWorkflow) execution(root rootChoice) (workflow.ExecutionGraph, map[driver.ProfileRef]agentprofile.ProfileV1, error) {
	profiles := make(map[driver.ProfileRef]agentprofile.ProfileV1, len(w.profiles))
	for ref, p := range w.profiles {
		profiles[ref] = *p
	}
	graph, err := workflow.NewExecutionGraph(w.graph, profiles)
	if err != nil {
		return workflow.ExecutionGraph{}, nil, workflowFailure(err)
	}
	if p := root.grants; p != nil {
		p.Digest = p.digest(w.ref, w.workspace, w.workspaceID, graph, root.evidence, root.planets)
	}
	return graph, profiles, nil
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

func (c *Core) resumeWorkflowRoot(snapshot *providerconfig.Snapshot, s *treeState, previous driver.Selection, wf *workflowTurn, lang promptlang.Language) (rootChoice, error) {
	w, profiles, err := c.workflowSnapshots.Read(s.workflowRef, s.workflowDigest)
	if err != nil {
		return rootChoice{}, errStorage
	}
	graph, err := workflow.NewExecutionGraph(w, profiles)
	if err != nil || !reflect.DeepEqual(graph, s.workflow.Graph) {
		return rootChoice{}, errStorage
	}
	if w.ContainsID(c.shouldWithholdInput) {
		return rootChoice{}, localipc.CommandError("credential_unavailable")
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
	root, err := c.admitExistingProfile(snapshot, s, localipc.StartTurnParams{PromptLanguage: lang}, previous, s.limits, false, p)
	if err != nil {
		return rootChoice{}, err
	}
	root.spec.WorkflowStar = true
	root.spec.RetainedWorkflowTools = s.strictAcceptance == nil
	if err := root.spec.CheckHostTools(root.adapter.caps); err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	if p := s.workflowGrants; p != nil {
		if p.Domain != c.workflowPermissionDomain() {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		if err := p.check(graph.StarID(), root.spec.Selection, root.evidence); err != nil {
			return rootChoice{}, selectionFailure(err)
		}
	}
	if a := wf.control; a != nil && a.NodeID != "" {
		if node, _ := graph.Node(a.NodeID); node.Kind == workflow.Planet {
			choice, err := c.checkWorkflowPlanet(s, root, node, profiles[*node.ProfileRef], a.Model)
			if err != nil {
				return rootChoice{}, err
			}
			if a.Model != "" && s.workflowGrants == nil {
				wf.amendment = new(planetModel(node.NodeID, choice))
			}
		}
	}
	wf.profiles = profiles
	return root, nil
}

func allowsSeedContext(rules *tools.ParsedPermissionRules) bool {
	_, askTask := rules.WorkflowToolAccess("task")
	return !askTask && rules.AllowsNotebookContext()
}

// Reuse the notebook when the same supervisor has already received the
// request. Otherwise the new supervision page alone carries the verified
// input. Never add it to the successor's admission or bypass a tool approval.
func (c *Core) seedRecoveryInput(s *treeState, row startRecord, rules *tools.ParsedPermissionRules, handle driver.Handle) (string, error) {
	goal, ok := s.seedRecoveryGoal(driver.Selection(row.Selection), row.Binding)
	if !ok || !rules.AllowsWorkflowSupplement() {
		return "", selectionFailure(driver.PermissionUnsupported)
	}
	q := c.notebookReader(c.life, s)
	known := q.known(goal, 1)
	if !known && (!allowsSeedContext(rules) || workflowHandleApprovals(handle) != (workflowApprovals{})) {
		return "", selectionFailure(driver.PermissionUnsupported)
	}
	policy := c.sharedReadPolicy()
	text, _, err := q.readView(s.sharedView(goal))
	if err != nil {
		return "", err
	}
	if text == "" || !policy.matches(c.sharedReadPolicy()) {
		return "", localipc.CommandError("invalid_input")
	}
	if known {
		return "", nil
	}
	return text, nil
}

func (wf *workflowTurn) bindStart(r *turn, row *startRecord, snapshot *providerconfig.Snapshot) error {
	s := r.tree.state
	var attempt workflow.Attempt
	if s.workflow == nil {
		row.WorkflowVersion, row.WorkflowRef = workflowVersion, wf.ref
		row.WorkflowGraph, row.WorkflowDigest, row.WorkflowModels = wf.graph, wf.digest, wf.models
		row.WorkflowGrants = wf.permissions
		row.StrictAcceptance = new(wf.strictAcceptance)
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
	rules := snapshot.PermissionRules
	if row.Binding.HostTools.NotebookRegistered && mixedSupplementRules(rules.Summary()) && rules.AllowsWorkflowSupplement() {
		row.WorkflowAttempt.SupplementRulesSHA256 = new(rules.Summary().SHA256)
	}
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

// Only explicit launch and policy rejections from Resume precede delivery
// of the turn. A timeout or an arbitrary transport error is inconclusive.
func (a driverAdapter) workflowLaunchRejected(err error) bool {
	return a.launchRejection != nil && a.launchRejection(err) != "" &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, driver.HandoffUnconfirmed) && !errors.Is(err, localipc.CommandError(driver.HandoffUnconfirmed))
}

func (c *Core) continueWorkflow(r *turn) {
	t := r.tree
	next := &workflowTurn{access: r.profileAccess, previousRunID: r.id}
	_, err := c.startTurn(localipc.StartTurnParams{Workspace: r.workspace, SessionID: &t.id, PromptLanguage: r.promptLanguage}, next)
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
