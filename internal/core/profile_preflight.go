package core

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// ProfilePreflight checks a new admission. No result reserves a slot, pins a
// template or authorizes a later turn to skip its own admission checks.
func (c *Core) ProfilePreflight(ctx context.Context, params localipc.ProfilePreflightParams) (result localipc.ProfilePreflightResult, err error) {
	if !c.beginActivity() {
		return result, errClosing
	}
	defer c.endActivity()
	workspace, info, id, err := resolveWorkspace(params.Workspace)
	if err != nil {
		return result, errInvalidWorkspace
	}
	// Templates use the tree workspace. A child inheriting an isolated
	// checkout reads only its project rules from that checkout.
	rulesWorkspace := workspace
	var parent childParent
	var snapshot *providerconfig.Snapshot
	basis := "running"
	if a := params.Parent; a != nil {
		ref := ParentRef{TreeID: a.TreeID, RunID: a.RunID, TaskID: a.TaskID, Seq: a.AdmissionSeq}
		t := c.tree(ref.TreeID)
		defer c.releaseTree(t)
		if !t.mu.lockUntil(ctx) {
			return result, context.Cause(ctx)
		}
		defer t.mu.Unlock()
		parent, rulesWorkspace, err = c.preflightParent(t, ref, info, id)
		if err != nil {
			return result, err
		}
		r := t.lease.Load()
		snapshot = r.snapshot
		params.NoProfileCandidates = params.NoProfileCandidates || r.profileAccess.noCandidates
		params.NoAntigravity = params.NoAntigravity || r.profileAccess.noAntigravity
	}
	p, err := c.resolveProfile(ctx, workspace, params.Ref)
	if err != nil {
		return result, err
	}
	if err := localipc.CheckProfileAccess(p, params.NoProfileCandidates, params.NoAntigravity); err != nil {
		return result, err
	}
	if params.Parent == nil {
		snapshot, basis = c.preflightSnapshot()
	}
	result = localipc.ProfilePreflightResult{Ref: params.Ref, Basis: basis, PermissionCeiling: p.Permissions()}
	if snapshot == nil {
		result.State, result.Reason = "blocked", "config_error"
		return result, nil
	}

	var selected driver.Selection
	result.State, result.Reason = "allowed", "supported"
	switch {
	case params.Parent != nil:
		var choice childChoice
		choice, err = c.prepareChild(snapshot, parent, NodeSpec{ProfileRef: &params.Ref}, taskNode{}, "", &p)
		if err == nil {
			selected = choice.binding.selection
			if choice.mode == isolateWorktree {
				// Project rules belong to the checkout that execution will create.
				result.State, result.Reason = "conditional", "worktree_checkout_required"
			} else {
				_, err = c.resolveProfileRules(rulesWorkspace, selected, choice.adapter.kind, params.Ref, p.InitialPrompt)
			}
		}
	case p.Kind == agentprofile.Planet:
		_, err = c.checkUnparentedProfile(snapshot, workspace, p, "", nil)
		result.State, result.Reason = "conditional", "parent_required"
	default:
		var choice rootChoice
		choice, _, err = c.chooseProfileRoot(snapshot, workspace, params.Ref, p, localipc.StartTurnParams{NoAntigravity: params.NoAntigravity}, nil)
		selected = choice.spec.Selection
	}
	if err != nil {
		// Preserve only the admission code, including for detailed rules errors.
		var code localipc.CommandError
		if !errors.As(err, &code) {
			errors.As(selectionFailure(err), &code)
		}
		if code == "engine_error" || code == "unsupported_command" {
			return localipc.ProfilePreflightResult{}, code
		}
		result.State, result.Reason = "blocked", string(code)
	} else if selected.Driver != "" {
		selected.BackendRef = ""
		result.Selection = new(handoffSelection(selected))
	}
	return result, nil
}

// The first successful execution still chooses the configuration and slot
// limit. A prospective read owns only its local copy of the inputs.
func (c *Core) preflightSnapshot() (*providerconfig.Snapshot, string) {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	in, err := c.readConfigInputs()
	if err != nil {
		return nil, "prospective"
	}
	if c.runtimeRevision == in.Revision(c.configKey[:]) && in.ReferencesCurrent(c.snapshot) {
		return c.snapshot, "running"
	}
	// Terminal workflow decisions verify existing bindings. New profile
	// admissions independently require the current compact slot.
	snapshot, _ := in.ResumeSnapshot()
	return snapshot, "prospective"
}

// The tree lock pins both the committed ancestry and the caller's checkout.
func (c *Core) preflightParent(t *turnTree, ref ParentRef, info os.FileInfo, id string) (childParent, string, error) {
	const mismatch = localipc.CommandError(driver.TaskParentMismatch)
	r := t.lease.Load()
	if r == nil || r.id != ref.RunID || r.workspaceID != id || !workspaceMatches(r.workspace, info, id) {
		return childParent{}, "", mismatch
	}
	if t.problem != nil {
		return childParent{}, "", errStorage
	}
	s := t.state
	if _, err := s.parentPath(ref); err != nil {
		return childParent{}, "", mismatch
	}
	c.mu.Lock()
	owner := r.calls[ref.TaskID]
	active := !c.closing && t.lease.Load() == r && owner != nil && owner.ref == ref && owner.held && preflightActive(owner, time.Now())
	c.mu.Unlock()
	if !active {
		return childParent{}, "", mismatch
	}
	workspace, err := c.childProfileWorkspace(r, ref.TaskID)
	return s.childParent(ref.TaskID, owner.adapter), workspace, err
}

// Core.mu is held. Inspect delayed deadlines without expiring calls, sampling
// a backend meter or changing the timers of this invocation or its ancestors.
func preflightActive(call *scheduledCall, now time.Time) bool {
	for ; call != nil; call = call.parent {
		deadline := call.nextDeadline()
		if call.retired || call.sealed || call.reason != "" || !deadline.IsZero() && !deadline.After(now) {
			return false
		}
	}
	return true
}

// Reject what is already known without inventing a parent model or granting
// any effects. Only prepareChild may produce an actual child selection.
func (c *Core) checkUnparentedProfile(snapshot *providerconfig.Snapshot, workspace string, p agentprofile.ProfileV1, parentModel string, node *workflow.Node) (*profileCandidate, error) {
	if snapshot.CompactCredentialsMissing() {
		return nil, localipc.CommandError("config_error")
	}
	var override string
	if node == nil {
		if err := p.CheckModalities(); err != nil {
			return nil, err
		}
	} else if _, err := node.MediaRequirements(); err != nil {
		return nil, err
	} else {
		override = node.Model
	}
	if !snapshot.HasRole(p.Role) {
		return nil, driver.UnknownRole
	}
	if profileModel(snapshot, p, parentModel, override) == "" {
		return nil, nil
	}
	pick, _, err := c.firstProfileCandidate(snapshot, workspace, p, parentModel, override)
	if err != nil {
		return nil, err
	}
	selected := pick.selection(p)
	_, adapter, err := c.selectChild(snapshot, NodeSpec{Selection: selected}, driver.Selection{}, taskNode{})
	if err != nil {
		return pick, err
	}
	if !adapter.caps.StrictPlan && (p.Mode == driver.Plan || p.Role == driver.RoleExplore || p.Permissions()&driver.MutatingEffects == 0) {
		return pick, driver.StrictPlanUnsupported
	}
	binding, err := adapter.prepare(c, snapshot, selected)
	if err == nil && node != nil {
		err = c.checkWorkflowMedia(snapshot, binding.selection, &p, *node)
	}
	return pick, err
}
