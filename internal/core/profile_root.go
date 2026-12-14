package core

import (
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

func (c *Core) profileRootCandidate(snapshot *providerconfig.Snapshot, workspace string, ref driver.ProfileRef, p agentprofile.ProfileV1, star *workflow.Node) (rootCandidate, error) {
	if p.Kind != agentprofile.Star || p.Worktree != agentprofile.Inherit {
		return rootCandidate{}, selectionFailure(driver.InvalidSelection)
	}
	var override string
	if star != nil {
		override = star.Model
	}
	pick, q, err := c.firstProfileCandidate(snapshot, workspace, p, "", override)
	if err != nil {
		return rootCandidate{}, selectionFailure(err)
	}
	return rootCandidate{
		selection: pick.selection(p), profile: recordProfile(ref, p), template: &p, star: star, candidate: pick, candidates: q,
	}, nil
}

// First admission and preflight use the same snapshot-based checks. The
// caller owns freezing the template, binding the backend and opening a turn.
func (c *Core) chooseProfileRoot(snapshot *providerconfig.Snapshot, workspace string, ref driver.ProfileRef, p agentprofile.ProfileV1, params localipc.StartTurnParams, star *workflow.Node) (rootChoice, *profileCandidate, error) {
	if snapshot.CompactCredentialsMissing() {
		return rootChoice{}, nil, localipc.CommandError("config_error")
	}
	base, err := c.profileRootCandidate(snapshot, workspace, ref, p, star)
	if err != nil {
		return rootChoice{}, nil, err
	}
	choice, err := c.admitRoot(snapshot, params, workspace, base, false)
	return choice, base.candidate, err
}

func (c *Core) chooseExistingRoot(snapshot *providerconfig.Snapshot, state *treeState, params localipc.StartTurnParams, previous driver.Selection, limits treeLimits, handoff bool) (rootChoice, error) {
	record := state.rootProfile
	if record == (profileRecord{}) {
		if params.ProfileRef != nil {
			return rootChoice{}, selectionFailure(driver.BindingMismatch)
		}
		return c.admitRoot(snapshot, params, state.workspace, rootCandidate{
			selection: previous, prior: state.rootEvidence(), limit: state.rootPermissionLimit(), limits: limits,
		}, handoff)
	}
	if params.ProfileRef != nil && *params.ProfileRef != record.Ref {
		return rootChoice{}, selectionFailure(driver.BindingMismatch)
	}
	p, err := c.frozenProfile(record)
	if err != nil {
		return rootChoice{}, err
	}
	if err := turnProfileAccess(params).check(p); err != nil {
		return rootChoice{}, err
	}
	return c.admitExistingProfile(snapshot, state, params, previous, limits, handoff, p)
}

func (c *Core) admitExistingProfile(snapshot *providerconfig.Snapshot, state *treeState, params localipc.StartTurnParams, previous driver.Selection, limits treeLimits, handoff bool, p agentprofile.ProfileV1) (rootChoice, error) {
	// An explicit template describes the original backend. A confirmed
	// handoff may have changed the current one without changing the profile.
	current := state.rootEvidence().Candidate
	if !state.firstBinding.Candidate.matches(p) || current != nil && current.Source == "profile" && !current.matches(p) {
		return rootChoice{}, errStorage
	}
	base := rootCandidate{
		selection: previous, prior: state.rootEvidence(), limit: state.rootPermissionLimit(), limits: limits,
		profile: state.rootProfile, template: &p, candidate: current,
	}
	if state.workflow != nil {
		graph := state.workflow.Graph
		star, _ := graph.Node(graph.StarID())
		base.star = &star
		if previous.Model == state.firstRoot.Model {
			base.candidate = state.firstBinding.Candidate
		} else if previous.Model != state.selection.Model {
			base.candidate = nil // New one-turn default-slot amendment.
		}
	}
	return c.admitRoot(snapshot, params, state.workspace, base, handoff)
}
