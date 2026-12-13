package core

import (
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

// First admission and preflight use the same snapshot-based checks. The
// caller owns freezing the template, binding the backend and opening a turn.
func (c *Core) chooseProfileRoot(snapshot *providerconfig.Snapshot, workspace string, ref driver.ProfileRef, p agentprofile.ProfileV1, params localipc.StartTurnParams, star *workflow.Node) (rootChoice, error) {
	if p.Kind != agentprofile.Star || p.Worktree != agentprofile.Inherit {
		return rootChoice{}, selectionFailure(driver.InvalidSelection)
	}
	selected, err := profileSelection(snapshot, p, "")
	if err != nil {
		return rootChoice{}, selectionFailure(err)
	}
	return c.admitRoot(snapshot, params, workspace, rootCandidate{
		selection: selected, profile: recordProfile(ref, p), template: &p, star: star,
	}, false)
}

func (c *Core) chooseExistingRoot(state *treeState, params localipc.StartTurnParams, previous driver.Selection, limits treeLimits, handoff bool) (rootChoice, error) {
	record := state.rootProfile
	if record == (profileRecord{}) {
		return c.chooseRoot(params, state.workspace, previous, state.rootPermissionLimit(), limits, handoff)
	}
	if params.ProfileRef != nil && *params.ProfileRef != record.Ref {
		return rootChoice{}, selectionFailure(driver.BindingMismatch)
	}
	p, err := c.frozenProfile(record)
	if err != nil {
		return rootChoice{}, err
	}
	return c.admitExistingProfile(state, params, previous, limits, handoff, p)
}

func (c *Core) admitExistingProfile(state *treeState, params localipc.StartTurnParams, previous driver.Selection, limits treeLimits, handoff bool, p agentprofile.ProfileV1) (rootChoice, error) {
	// An explicit template describes the original backend. A confirmed
	// handoff may have changed the current one without changing the profile.
	if b := p.Binding; b.Driver != "" && (b.Driver != state.firstRoot.Driver || b.Model != state.firstRoot.Model) {
		return rootChoice{}, errStorage
	}
	base := rootCandidate{
		selection: previous, limit: &state.firstRoot.Permission, limits: limits,
		profile: state.rootProfile, template: &p,
	}
	if state.workflow != nil {
		graph := state.workflow.Graph
		star, _ := graph.Node(graph.StarID())
		base.star = &star
	}
	return c.admitRoot(nil, params, state.workspace, base, handoff)
}
