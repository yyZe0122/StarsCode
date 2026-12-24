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
		params.PromptLanguage = r.promptLanguage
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
		snapshot, basis, err = c.preflightInputs()
	}
	result = localipc.ProfilePreflightResult{Ref: params.Ref, Basis: basis, PermissionCeiling: p.Permissions()}
	if snapshot == nil {
		result.State, result.Reason = "blocked", "config_error"
		result.Failure = knownFailure(err)
		if result.Failure == nil {
			result.Failure = knownFailure(localipc.CommandError("config_error"))
		}
		return result, nil
	}

	var selected driver.Selection
	var candidate *profileCandidate
	result.State, result.Reason = "allowed", "supported"
	switch {
	case params.Parent != nil:
		candidate, err = c.preflightPlanetCandidate(ctx, snapshot, workspace, p, parent.selection.Model, "", "", func(pick *profileCandidate) error {
			parent.candidate = pick
			choice, err := c.prepareChild(snapshot, parent, NodeSpec{ProfileRef: &params.Ref}, taskNode{}, "", &p)
			if err != nil {
				return err
			}
			selected = choice.binding.selection
			if choice.mode == isolateWorktree {
				// Project rules belong to the checkout that execution will create.
				result.State, result.Reason = "conditional", "worktree_checkout_required"
				return nil
			}
			_, err = c.resolveProfileRules(params.PromptLanguage, rulesWorkspace, selected, choice.adapter.kind, params.Ref, p.InitialPrompt)
			return err
		})
	case p.Kind == agentprofile.Planet:
		candidate, err = c.checkUnparentedProfile(ctx, snapshot, workspace, p, "", nil, "")
		result.State, result.Reason = "conditional", "parent_required"
	default:
		var roots []rootChoice
		roots, candidate, err = c.profileRoots(ctx, snapshot, workspace, params.Ref, p, localipc.StartTurnParams{
			PromptLanguage: params.PromptLanguage, NoAntigravity: params.NoAntigravity,
		}, nil)
		if err == nil {
			selected = roots[0].spec.Selection
		}
	}
	if err := c.templateReadError(ctx, nil); err != nil {
		return localipc.ProfilePreflightResult{}, err
	}
	if err != nil {
		// Preserve only the admission code, including for detailed rules errors.
		var code localipc.CommandError
		if !errors.As(err, &code) {
			errors.As(selectionFailure(err), &code)
		}
		if code == "engine_error" || code == "unsupported_command" {
			return localipc.ProfilePreflightResult{}, publicFailure(code, err)
		}
		result.State, result.Reason = "blocked", string(code)
		result.Failure = knownFailure(err)
	} else {
		if selected.Driver != "" {
			selected.BackendRef = ""
			result.Selection = new(handoffSelection(selected))
		}
		if params.IncludeBudget {
			result.Budget = candidateBudget(snapshot, candidate)
		}
	}
	return result, nil
}

func candidateBudget(snapshot *providerconfig.Snapshot, pick *profileCandidate) *localipc.ModelBudget {
	if pick == nil || pick.selected().Driver != driver.NativeID {
		return nil
	}
	return nativeBudget(snapshot, pick.selected().Model)
}

// The first successful execution still chooses the configuration and slot
// limit. A prospective read owns only its local copy of the inputs.
func (c *Core) preflightSnapshot() (*providerconfig.Snapshot, string) {
	snapshot, basis, _ := c.preflightInputs()
	return snapshot, basis
}

func (c *Core) preflightInputs() (*providerconfig.Snapshot, string, error) {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	in, err := c.readConfigInputs()
	if err != nil {
		return nil, "prospective", err
	}
	revision := in.Revision(c.configKey[:])
	if c.runtimeRevision == revision && in.ReferencesCurrent(c.snapshot) {
		return c.snapshot, "running", nil
	}
	// Terminal workflow decisions verify existing bindings. New profile
	// admissions independently require the current compact slot.
	snapshot, err := in.ResumeSnapshot()
	if err == nil {
		snapshot.SavedRevision = revision
	}
	return snapshot, "prospective", err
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

// Fixed bindings retain their ordered candidate policy. For an automatic
// planet the inherited model is only an example, subject to actual admission.
func (c *Core) preflightPlanetCandidate(ctx context.Context, snapshot *providerconfig.Snapshot, workspace string, p agentprofile.ProfileV1, parent, override, intent string, check func(*profileCandidate) error) (*profileCandidate, error) {
	if p.Kind != agentprofile.Planet {
		return nil, driver.InvalidSelection
	}
	var first *profileCandidate
	var problem error
	for _, model := range profileTargets(snapshot, p, parent, override) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pick, _, err := c.firstProfileCandidate(snapshot, workspace, p, parent, model, intent)
		if err == nil && p.Binding.Slot == agentprofile.DefaultSlot && override == "" {
			err = c.checkPlanetTarget(ctx, snapshot, workspace, pick.selection(p))
		}
		if err == nil {
			err = check(pick)
		}
		if err == nil {
			return pick, nil
		}
		if problem == nil {
			first, problem = pick, err
		}
	}
	if problem == nil {
		problem = driver.ModelUnavailable
	}
	return first, problem
}

// Reject what is already known without inventing a parent model or granting
// any effects. Only prepareChild may produce an actual child selection.
func (c *Core) checkUnparentedProfile(ctx context.Context, snapshot *providerconfig.Snapshot, workspace string, p agentprofile.ProfileV1, parentModel string, node *workflow.Node, intent string) (*profileCandidate, error) {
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
	return c.preflightPlanetCandidate(ctx, snapshot, workspace, p, parentModel, override, intent, func(pick *profileCandidate) error {
		p := workflowExecutionProfile(p, intent, c.drivers[pick.selected().Driver].caps.Workflow)
		selected := pick.selection(p)
		_, adapter, err := c.selectChild(snapshot, NodeSpec{Selection: selected}, driver.Selection{}, taskNode{})
		if err != nil {
			return err
		}
		if !adapter.caps.CanRunPlanet() || p.Worktree == agentprofile.Isolated && adapter.kind != nativeDriver {
			return driver.PermissionUnsupported
		}
		if adapter.kind == officialDriver && !c.log.Persistent() {
			return persistentDriverError(adapter.name)
		}
		// Check only the template and global ceilings here. There is no
		// parent yet to authorize further delegation or determine depth.
		selected.PermissionRules = snapshot.PermissionRules.Summary()
		selected, err = adapter.admit(selected, driver.Admission{
			Ancestor: p.Permissions(), Requested: providerconfig.EffectPermissions(snapshot.Chat, snapshot.MCP) & driver.MutatingEffects,
			ApprovalBridge: c.bindInteractions != nil,
		})
		if err != nil {
			return err
		}
		if p.Worktree == agentprofile.Isolated {
			if err := c.checkNewWorktree(selected); err != nil {
				return err
			}
		}
		binding, err := adapter.prepare(c, snapshot, selected)
		if err == nil {
			err = c.bindOfficialEffort(snapshot, &binding, pick.effort(), false)
		}
		if err == nil && node != nil {
			err = c.checkWorkflowMedia(snapshot, binding.selection, &p, *node)
		}
		return err
	})
}
