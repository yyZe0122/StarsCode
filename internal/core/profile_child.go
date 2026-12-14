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
	limitedSteps  bool
}

func (s *treeState) childParent(id string, adapter driverAdapter) childParent {
	node, call := s.nodes[id], s.calls[id]
	return childParent{
		workspace: s.workspace, workspaceID: s.workspaceID,
		selection: call.selection, adapter: adapter, limits: s.limits, depth: node.depth, nodes: len(s.nodes),
		isolated: node.worktreeOwner != "", rulesReady: adapter.kind != officialDriver || s.rulesReady(id),
		limitedSteps: call.budget.LimitedSteps, workflow: s.workflow != nil, workflowModel: s.firstRoot.Model,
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
	// Keep frozen children and workflow steps independent of the policy
	// for a new ordinary delegation, even for an exact project reference.
	if !parent.workflow && req.TaskID == "" && req.ProfileRef != nil && req.ProfileRef.Scope == driver.ProjectScope {
		return childChoice{}, driver.PermissionUnsupported
	}
	if parent.adapter.kind == officialDriver && !parent.rulesReady {
		return childChoice{}, fmt.Errorf("%s task admission requires confirmed per-turn rules", parent.adapter.name)
	}
	return c.planChild(snapshot, parent, req, first, id, profile)
}

// An advisory directory is prepared before official initialization can
// acknowledge the rules. Only prepareChild may authorize an actual request.
func (c *Core) planChild(snapshot *providerconfig.Snapshot, parent childParent, req NodeSpec, first taskNode, id string, profile *agentprofile.ProfileV1) (childChoice, error) {
	var none childChoice
	resume := req.TaskID != ""
	isolate := req.Worktree != nil && *req.Worktree
	if resume {
		if err := c.verifySession(snapshot, first.selection, first.binding); err != nil {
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
		} else if pick == nil {
			parentModel, override := parent.selection.Model, ""
			if parent.workflow {
				parentModel, override = parent.workflowModel, requested.Model
			}
			var q *profileCandidates
			var err error
			pick, q, err = c.firstProfileCandidate(snapshot, parent.workspace, *profile, parentModel, override)
			if err != nil {
				return none, err
			}
			if !parent.workflow && len(profile.Fallbacks) != 0 {
				candidates = q
			}
		}
		if !pick.matches(*profile) {
			return none, errStorage
		}
		selected, err := childProfileSelection(*profile, requested, parent, first.selection, pick)
		if err != nil {
			return none, err
		}
		req.Selection = selected
		if !resume {
			isolate = profile.Worktree == agentprofile.Isolated
		}
	}
	selected, adapter, err := c.selectChild(snapshot, req, parent.selection, first)
	if err != nil {
		return none, err
	}
	if req.Worktree != nil && *req.Worktree != isolate {
		return none, driver.WorktreeBindingMismatch
	}
	depth := parent.depth + 1
	if depth > parent.limits.MaxDepth {
		return none, driver.TreeDepthLimit
	}
	if adapter.checkChild != nil {
		if err := adapter.checkChild(req, parent.selection, first, selected); err != nil {
			return none, err
		}
	}
	if !parent.adapter.caps.HostTasks || parent.selection.Permission&driver.Task == 0 {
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
	binding, err := c.chooseChild(snapshot, adapter, req, selected, ancestor, first, id, depth == parent.limits.MaxDepth, isolate || parent.isolated)
	if err != nil {
		return none, err
	}
	if isolate && !resume {
		if !c.log.Persistent() {
			return none, driver.WorktreeRequiresHost
		}
		if binding.selection.Permission&driver.FileWrite == 0 {
			return none, driver.PermissionUnsupported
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
		if parent.limitedSteps && adapter.limitedSteps != nil {
			return none, adapter.limitedSteps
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
	return childChoice{binding: binding, evidence: evidence, adapter: adapter, mode: mode, candidates: candidates}, nil
}

func childProfileSelection(p agentprofile.ProfileV1, requested driver.Selection, parent childParent, first driver.Selection, pick *profileCandidate) (driver.Selection, error) {
	if parent.workflow && first.Driver != "" && requested.Model != "" {
		return driver.Selection{}, driver.BindingMismatch
	}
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
