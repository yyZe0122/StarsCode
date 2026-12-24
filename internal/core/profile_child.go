package core

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// The caller holds the tree lock and has verified the active parent and edge.
func (c *Core) childProfile(ctx context.Context, r *turn, parentID string, req NodeSpec, first taskNode) (*agentprofile.ProfileV1, driver.ProfileRef, error) {
	ref := first.profile.Ref
	if req.TaskID != "" {
		if req.ProfileRef != nil && (ref == (driver.ProfileRef{}) || *req.ProfileRef != ref) {
			return nil, ref, selectionFailure(driver.BindingMismatch)
		}
		if ref == (driver.ProfileRef{}) {
			return nil, ref, nil
		}
		if r.workflowProfiles == nil {
			p, err := c.frozenProfile(first.profile)
			if err == nil {
				err = r.profileAccess.check(p)
			}
			return &p, ref, err
		}
	} else {
		if req.ProfileRef == nil {
			return nil, ref, nil
		}
		ref = *req.ProfileRef
	}
	if _, err := c.childProfileWorkspace(r, parentID); err != nil {
		return nil, ref, err
	}
	if r.workflowProfiles != nil {
		p, err := r.workflowProfile(ref)
		return p, ref, err
	}
	// Profiles are scoped to the tree's verified workspace, including for
	// descendants executing in a retained checkout.
	p, err := c.resolveProfile(ctx, r.workspace, ref)
	if err == nil {
		err = r.profileAccess.check(p)
	}
	return &p, ref, err
}

// Return the caller's actual directory for inherited project rules. Execution
// also verifies the Git binding before dispatching a retained checkout.
func (c *Core) childProfileWorkspace(r *turn, parentID string) (string, error) {
	if _, id, err := directoryInfo(r.workspace); err != nil || id != r.workspaceID {
		return "", errInvalidWorkspace
	}
	nodes := r.tree.state.nodes
	owner := nodes[parentID].worktreeOwner
	if owner == "" {
		return r.workspace, nil
	}
	root, err := c.worktreeRoot()
	if err != nil {
		return "", errWorktreeRoot
	}
	node := nodes[owner]
	path := filepath.Join(root, node.worktree.Key)
	if _, id, err := directGitDirectory(path); err != nil || id != node.retained.DirectoryID {
		return "", errWorktreeLost
	}
	return path, nil
}

type childParent struct {
	workspace     string
	workspaceID   string
	candidate     *profileCandidate
	selection     driver.Selection
	adapter       driverAdapter
	limits        treeLimits
	depth, nodes  int
	isolated      bool
	workflow      bool
	workflowModel string
	rulesReady    bool
	// Effective policy for this call, including ancestor restrictions.
	requireApproval bool
}

func (s *treeState) childParent(id string, adapter driverAdapter) childParent {
	node, call := s.nodes[id], s.calls[id]
	return childParent{
		workspace: s.workspace, workspaceID: s.workspaceID,
		selection: call.selection, adapter: adapter, limits: s.limits, depth: node.depth, nodes: len(s.nodes),
		isolated: node.worktreeOwner != "", rulesReady: adapter.kind != officialDriver || s.rulesReady(id),
		requireApproval: call.requireApproval,
		workflow:        s.workflow != nil, workflowModel: s.firstRoot.Model,
	}
}

type childChoice struct {
	binding    driverBinding
	evidence   sessionBinding
	adapter    driverAdapter
	mode       string
	candidates *profileCandidates
}

// prepareChild is shared by admission and preflight. It needs a verified
// parent and a known snapshot, and never binds a backend or reads AGENTS.
func (c *Core) prepareChild(snapshot *providerconfig.Snapshot, parent childParent, req NodeSpec, first taskNode, id string, profile *agentprofile.ProfileV1) (childChoice, error) {
	if parent.adapter.kind == officialDriver && !parent.rulesReady {
		return childChoice{}, fmt.Errorf("%s task admission requires confirmed per-turn rules", parent.adapter.name)
	}
	return c.planChild(c.life, snapshot, parent, req, first, id, profile)
}

// An advisory directory is prepared before official initialization can
// acknowledge the rules. Only prepareChild may authorize an actual request.
func (c *Core) planChild(ctx context.Context, snapshot *providerconfig.Snapshot, parent childParent, req NodeSpec, first taskNode, id string, profile *agentprofile.ProfileV1) (childChoice, error) {
	if !parent.workflow && req.TaskID == "" && profile != nil && profile.Binding.Slot == agentprofile.DefaultSlot &&
		parent.candidate == nil && req.Selection.Model == "" {
		// Omission accepts the first legal preference, just as in preflight.
		// This only examines local options before a single admission.
		var choice childChoice
		_, err := c.preflightPlanetCandidate(ctx, snapshot, parent.workspace, *profile, parent.selection.Model, "", "", func(pick *profileCandidate) error {
			parent.candidate = pick
			var err error
			choice, err = c.planSelectedChild(ctx, snapshot, parent, req, first, id, profile)
			return err
		})
		return choice, err
	}
	return c.planSelectedChild(ctx, snapshot, parent, req, first, id, profile)
}

func (c *Core) planSelectedChild(ctx context.Context, snapshot *providerconfig.Snapshot, parent childParent, req NodeSpec, first taskNode, id string, profile *agentprofile.ProfileV1) (childChoice, error) {
	var none childChoice
	resume := req.TaskID != ""
	isolate := req.Worktree != nil && *req.Worktree
	if req.Effort != nil && (resume || profile != nil || parent.workflow || !driver.SelectionValue(*req.Effort)) {
		return none, driver.InvalidSelection
	}
	if !parent.workflow && req.ProfileRef != nil {
		if req.Worktree != nil {
			return none, driver.WorktreeBindingMismatch
		}
		if req.Selection.Role != "" {
			return none, driver.BindingMismatch
		}
	}
	if resume && profile != nil && req.Selection.Model != "" {
		return none, driver.BindingMismatch
	}
	if resume {
		if err := c.verifyConnection(snapshot, first.selection, first.binding); err != nil {
			return none, err
		}
		isolate = first.worktreeOwner == req.TaskID
	}
	requested := req.Selection
	var candidates *profileCandidates
	pick := parent.candidate
	if profile != nil {
		if profile.Kind != agentprofile.Planet {
			return none, driver.InvalidSelection
		}
		if resume {
			pick = first.binding.Candidate
		} else if !parent.workflow && requested.Model != "" {
			selected, err := explicitProfileSelection(snapshot, *profile, requested.Model)
			if err != nil {
				return none, err
			}
			pick = &profileCandidate{Source: "amend", Steps: []candidateStep{{Driver: selected.Driver, Model: selected.Model, Reason: "selected"}}}
		} else if pick == nil {
			parentModel, override := parent.selection.Model, requested.Model
			if parent.workflow {
				parentModel = parent.workflowModel
			}
			var q *profileCandidates
			var err error
			pick, q, err = c.firstProfileCandidate(snapshot, parent.workspace, *profile, parentModel, override, "")
			if err != nil {
				return none, err
			}
			if !parent.workflow && len(profile.Fallbacks) != 0 {
				candidates = q
			}
		}
		if pick == nil || (parent.workflow || pick.Source != "amend") && !pick.matches(*profile) {
			return none, errStorage
		}
		selected, err := childProfileSelection(*profile, requested, first.selection, pick)
		if err != nil {
			return none, err
		}
		req.Selection = selected
		if !resume {
			isolate = profile.Worktree == agentprofile.Isolated
		}
	}
	plan, err := c.childPolicy(snapshot, parent, req, first, id, profile, isolate)
	if err != nil {
		return none, err
	}
	selected, adapter := plan.selection, plan.adapter
	// All task tools supply at most a model reference. Only an internal
	// NodeSpec can name an already selected driver and its backing model.
	toolModel := requested.Driver == "" && requested.Model != ""
	if !resume && profile == nil && (toolModel || req.Effort != nil) {
		if err := c.checkTaskTarget(snapshot, selected, req.Effort); err != nil {
			return none, err
		}
	}
	if !resume && !parent.workflow && profile != nil && requested.Model != "" {
		if err := c.checkPlanetTarget(ctx, snapshot, parent.workspace, selected); err != nil {
			return none, err
		}
	}
	binding, err := adapter.prepare(c, snapshot, selected)
	if err != nil {
		return none, err
	}
	if !resume && !parent.workflow && pick != nil && pick.Source == "amend" {
		pick, err = binding.manualCandidate(snapshot, "amend")
		if err != nil {
			return none, err
		}
	}
	if adapter.kind == officialDriver && (parent.requireApproval || first.binding.PermissionMode == "approval") {
		binding.permissionMode = "approval"
	}
	if resume {
		if first.scope != binding.scope {
			return none, errConnectionChanged
		}
		if err := first.binding.check(binding.evidence()); err != nil {
			return none, err
		}
	}
	if profile != nil {
		// Ordinary task accepts a text prompt and returns text. A workflow
		// checks the actual node ports against the selected model instead.
		if !parent.workflow {
			if err := profile.CheckModalities(); err != nil {
				return none, err
			}
		}
		if requested.Mode != "" && requested.Mode != binding.selection.Mode {
			return none, driver.BindingMismatch
		}
		if requested.Permission != 0 && requested.Permission != binding.selection.Permission ||
			req.Permission != nil && *req.Permission&^binding.selection.Permission != 0 {
			return none, driver.PermissionEscalation
		}
	}
	evidence, err := binding.sessionEvidence(snapshot, first.binding.Compact)
	if err != nil {
		return none, err
	}
	evidence.Candidate = pick
	// Only published drivers have a replayable effort and host-tool
	// record. Internal adapters retain their own connection evidence.
	_, published := publishedV2DriverRules[selected.Driver]
	if resume {
		evidence.Effort, evidence.HostTools = first.binding.Effort, first.binding.HostTools
	} else if published {
		evidence.HostTools = adapter.caps.NewTaskTools(selected.Permission, parent.workflow)
		if profile == nil {
			effort := binding.effort
			if req.Effort != nil {
				effort = *req.Effort
			}
			evidence.Effort = &effort
		}
	}
	spec := driver.TurnSpec{Selection: selected, Child: true, WorkflowPlanet: parent.workflow,
		RequireApproval: evidence.PermissionMode == "approval", HostTools: evidence.registeredTools(selected)}
	if err := spec.CheckHostTools(adapter.caps); err != nil {
		return none, err
	}
	if published && !parent.workflow {
		step := candidateStep{Driver: selected.Driver, Model: selected.Model, Effort: binding.effort}
		if effort := evidence.childEffort(); effort != nil {
			step.Effort = *effort
		}
		if !step.safeTaskTarget(snapshot) {
			return none, driver.InvalidSelection
		}
	}
	if err := c.bindOfficialEffort(snapshot, &binding, evidence.childEffort(), req.Effort != nil); err != nil {
		return none, err
	}
	return childChoice{binding: binding, evidence: evidence, adapter: adapter, mode: plan.mode, candidates: candidates}, nil
}

type childPlan struct {
	selection driver.Selection
	adapter   driverAdapter
	mode      string
}

// childPolicy is shared with list_models. It uses no backend preparation,
// credential resolution, workspace inspection or profile discovery.
func (c *Core) childPolicy(snapshot *providerconfig.Snapshot, parent childParent, req NodeSpec, first taskNode, id string, profile *agentprofile.ProfileV1, isolate bool) (childPlan, error) {
	var none childPlan
	resume := req.TaskID != ""
	selected, adapter, err := c.selectChild(snapshot, req, parent.selection, first)
	if err != nil {
		return none, err
	}
	if req.Worktree != nil && *req.Worktree != isolate {
		return none, driver.WorktreeBindingMismatch
	}
	depth := parent.depth + 1
	if (parent.workflow || profile != nil) && !adapter.caps.CanRunPlanet() ||
		parent.requireApproval && !adapter.caps.InheritedApproval {
		return none, driver.PermissionUnsupported
	}
	if depth > parent.limits.MaxDepth {
		return none, driver.TreeDepthLimit
	}
	if adapter.checkChild != nil {
		if err := adapter.checkChild(req, parent.selection, first, selected); err != nil {
			return none, err
		}
	}
	if !snapshot.Chat.TaskEnabled() || !parent.adapter.caps.HostTasks || parent.selection.Permission&driver.Task == 0 ||
		parent.workflow && !parent.adapter.caps.CanSupervise() {
		return none, driver.PermissionEscalation
	}
	if !resume && parent.nodes >= parent.limits.MaxTreeNodes {
		return none, driver.TreeNodeLimit
	}
	mode := inheritWorktree
	if isolate {
		if parent.isolated {
			return none, driver.WorktreeNested
		}
		mode = isolateWorktree
	}
	// Task was checked on the real parent above. Its child ceiling includes
	// the complete profile mask, including an explicit zero.
	ancestor := parent.selection
	if profile != nil {
		ancestor.Permission &= profile.Permissions()
	}
	if parent.workflow {
		// Only the supervisor may delegate, even when a reusable profile
		// permits ordinary children to host tasks.
		ancestor.Permission &^= driver.Task
	}
	atLimit := depth == parent.limits.MaxDepth || adapter.taskNeedsNode && !resume && parent.nodes+1 >= parent.limits.MaxTreeNodes
	selected, err = c.chooseChild(snapshot, adapter, req, selected, ancestor, first, id, atLimit, isolate || parent.isolated)
	if err != nil {
		return none, err
	}
	if parent.requireApproval && adapter.kind == nativeDriver {
		if err := c.requireNativeApproval(&selected); err != nil {
			return none, err
		}
	}
	if isolate && !resume {
		if err := c.checkNewWorktree(selected); err != nil {
			return none, err
		}
	}
	return childPlan{selection: selected, adapter: adapter, mode: mode}, nil
}

func (c *Core) checkNewWorktree(selected driver.Selection) error {
	if !c.log.Persistent() {
		return driver.WorktreeRequiresHost
	}
	if selected.Permission&driver.FileWrite == 0 {
		return driver.PermissionUnsupported
	}
	return nil
}

func childProfileSelection(p agentprofile.ProfileV1, requested, first driver.Selection, pick *profileCandidate) (driver.Selection, error) {
	selected := pick.selection(p)
	if first.Driver != "" {
		if !sameTaskBinding(first, selected) {
			return driver.Selection{}, driver.BindingMismatch
		}
		selected = first
	}
	if requested.Driver != "" && requested.Driver != selected.Driver ||
		requested.Provider != "" && requested.Provider != selected.Provider ||
		requested.Model != "" && requested.Model != selected.Model ||
		requested.Role != "" && requested.Role != selected.Role ||
		requested.RequestedMode != "" && requested.RequestedMode != selected.RequestedMode ||
		requested.BackendRef != "" && requested.BackendRef != selected.BackendRef {
		return driver.Selection{}, driver.BindingMismatch
	}
	return selected, nil
}
