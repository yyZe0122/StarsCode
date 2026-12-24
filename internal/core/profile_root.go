package core

import (
	"context"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/agentenv"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

func (c *Core) profileRootCandidate(snapshot *providerconfig.Snapshot, workspace string, ref driver.ProfileRef, p agentprofile.ProfileV1, w *resolvedWorkflow, override string, manual bool) (rootCandidate, error) {
	if p.Kind != agentprofile.Star || p.Worktree != agentprofile.Inherit {
		return rootCandidate{}, selectionFailure(driver.InvalidSelection)
	}
	if w == nil && manual {
		selection, err := explicitProfileSelection(snapshot, p, override)
		if err != nil {
			return rootCandidate{}, selectionFailure(err)
		}
		return rootCandidate{selection: selection, profile: recordProfile(ref, p), template: &p}, nil
	}
	var star *workflow.Node
	var intent string
	if w != nil {
		star, intent = &w.star, w.intents[w.star.NodeID]
	}
	pick, q, err := c.firstProfileCandidate(snapshot, workspace, p, "", override, intent)
	if err != nil {
		return rootCandidate{}, selectionFailure(err)
	}
	policy := workflowPolicy(recordProfile(ref, p), intent, c.drivers[pick.selected().Driver].caps.Workflow, false)
	selected := pick.selection(p)
	selected.Role, selected.RequestedMode = policy.Role, policy.Mode
	return rootCandidate{
		selection: selected, profile: policy, template: &p, star: star, candidate: pick, candidates: q,
	}, nil
}

// Only explicit catalog references are eligible for automatic selection.
// A manual provider's arbitrary passthrough names are not catalog entries.
func profileTargets(snapshot *providerconfig.Snapshot, p agentprofile.ProfileV1, parent, override string) []string {
	if p.Binding.Slot != agentprofile.DefaultSlot || override != "" {
		return []string{override}
	}
	preferred := profileModel(snapshot, p, parent, "")
	var refs []string
	for _, model := range snapshot.Models {
		if _, err := snapshot.ModelDriver(model.ID); err == providerconfig.ErrInstanceDisabled {
			continue
		}
		if strings.ContainsAny(model.ID, "?#") {
			continue
		}
		refs = append(refs, model.ID)
		if model.ID == preferred {
			refs[0], refs[len(refs)-1] = model.ID, refs[0]
		}
	}
	return refs
}

// Only inspect local availability. Preflight must not open an official
// process or prepare authentication directories.
func (c *Core) checkAutomaticTarget(ctx context.Context, snapshot *providerconfig.Snapshot, workspace string, selected driver.Selection) error {
	if selected.Driver == driver.NativeID {
		return nil
	}
	instance, err := snapshot.OfficialInstance(selected.Driver, selected.Provider)
	if err != nil {
		return err
	}
	probe, err := agentenv.ProbeExecutable(ctx, instance, c.configDir, append(c.inspectionWorkspaces(), workspace))
	if err != nil {
		return err
	}
	if probe.State != "ok" {
		if f := executableFailure(probe.Reason); f != nil {
			return providerapi.WithFailure(driver.ModelUnavailable, f)
		}
		return driver.ModelUnavailable
	}
	return nil
}

func rootOverride(params localipc.StartTurnParams, w *resolvedWorkflow) string {
	if w != nil {
		return w.star.Model
	}
	if params.Model != nil {
		return *params.Model
	}
	return ""
}

// Preflight may display the first admissible example. Only startTurn can
// choose between multiple admitted models, after reserving any upload.
func (c *Core) profileRoots(ctx context.Context, snapshot *providerconfig.Snapshot, workspace string, ref driver.ProfileRef, p agentprofile.ProfileV1, params localipc.StartTurnParams, w *resolvedWorkflow) ([]rootChoice, *profileCandidate, error) {
	override := rootOverride(params, w)
	var roots []rootChoice
	var first *profileCandidate
	var problem error
	for _, model := range profileTargets(snapshot, p, "", override) {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		base, err := c.profileRootCandidate(snapshot, workspace, ref, p, w, model, params.Model != nil)
		var choice rootChoice
		if err == nil {
			choice, err = c.admitRoot(snapshot, params, workspace, base, false)
		}
		if err == nil && p.Binding.Slot == agentprofile.DefaultSlot && override == "" {
			if check := c.checkAutomaticTarget(ctx, snapshot, workspace, choice.spec.Selection); check != nil {
				err = selectionFailure(check)
			}
		}
		if err != nil {
			if problem == nil {
				first, problem = base.candidate, err
			}
			continue
		}
		roots = append(roots, choice)
		// Only retain this wider ceiling if the first one cannot cover
		// an actual official child. workflowRoots checks the whole graph.
		if w != nil && w.intents[w.star.NodeID] == localipc.WorkflowExecute && choice.adapter.caps.Workflow == driver.WorkflowScoped {
			wider := workflowPolicy(base.profile, localipc.WorkflowExecute, choice.adapter.caps.Workflow, true)
			if wider != base.profile {
				base.profile = wider
				if expanded, err := c.admitRoot(snapshot, params, workspace, base, false); err == nil && expanded.spec.Selection.Permission != choice.spec.Selection.Permission {
					roots = append(roots, expanded)
				}
			}
		}
	}
	if len(roots) != 0 {
		return roots, roots[0].evidence.Candidate, nil
	}
	if problem == nil {
		problem = localipc.CommandError(driver.ModelUnavailable)
	}
	return nil, first, problem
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
	initial := state.firstBinding.Candidate
	manual := state.workflow == nil && initial != nil && initial.Source == "amend"
	if !manual && !initial.matches(p) || current != nil && current.Source == "profile" && !current.matches(p) {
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
