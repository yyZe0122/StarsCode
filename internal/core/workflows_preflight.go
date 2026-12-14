package core

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type resolvedWorkflow struct {
	workspace string
	graph     workflow.WorkflowV1
	star      workflow.Node
	profiles  map[driver.ProfileRef]*agentprofile.ProfileV1
}

func (w resolvedWorkflow) checkAccess(access profileAccess) error {
	for _, p := range w.profiles {
		if p != nil {
			if err := access.check(*p); err != nil {
				return err
			}
		}
	}
	return nil
}

// A successful resolution contains every exact template needed for a new
// instance. Only preflight consumes partial results on ProfileConflict.
func (c *Core) resolveWorkflow(ctx context.Context, workspace string, ref workflow.Ref, mainModel string) (resolvedWorkflow, error) {
	if mainModel != "" && !workflow.ValidModel(mainModel) {
		return resolvedWorkflow{}, localipc.CommandError(driver.InvalidSelection)
	}
	store, workspace, err := c.workflowStore(ctx, workspace, "", false)
	if err != nil {
		return resolvedWorkflow{}, err
	}
	graph, err := store.Resolve(ref)
	if err != nil {
		return resolvedWorkflow{}, workflowFailure(err)
	}
	w := resolvedWorkflow{workspace: workspace, graph: graph, profiles: make(map[driver.ProfileRef]*agentprofile.ProfileV1)}
	var conflict error
	for _, n := range graph.Nodes {
		if err := c.templateReadError(ctx, nil); err != nil {
			return resolvedWorkflow{}, err
		}
		switch n.Kind {
		case workflow.HumanGate:
			continue
		case workflow.Star:
			// The launch choice belongs only to this admission. Freeze the
			// original graph, including the star's declared model, unchanged.
			w.star = n
			w.star.Model = cmp.Or(mainModel, n.Model)
		}
		key := *n.ProfileRef
		if p, seen := w.profiles[key]; seen {
			// Two nodes can share a template but declare different ports.
			if p != nil {
				if err := n.ValidateProfile(*p); err != nil {
					return resolvedWorkflow{}, err
				}
			}
			continue
		}
		p, err := store.ResolveNode(n)
		if errors.Is(err, driver.ProfileConflict) {
			conflict = driver.ProfileConflict
			w.profiles[key] = nil
			continue
		}
		if err != nil {
			return resolvedWorkflow{}, workflowFailure(err)
		}
		w.profiles[key] = &p
	}
	return w, c.templateReadError(ctx, conflict)
}

func (c *Core) WorkflowPreflight(ctx context.Context, params localipc.WorkflowPreflightParams) (localipc.WorkflowPreflightResult, error) {
	var result localipc.WorkflowPreflightResult
	if !c.beginActivity() {
		return result, errClosing
	}
	defer c.endActivity()
	w, err := c.resolveWorkflow(ctx, params.Workspace, params.Ref, params.MainModel)
	if err != nil && !errors.Is(err, driver.ProfileConflict) {
		return result, err
	}
	if err := w.checkAccess(profileAccess{noCandidates: params.NoProfileCandidates, noAntigravity: true}); err != nil {
		return result, err
	}
	snapshot, basis := c.preflightSnapshot()
	// Node order is canonical by ID. Resolve the star first, even when it
	// follows its planets, and never invent an all-effects parent.
	var root rootChoice
	var starPick *profileCandidate
	var rootErr error
	var parentModel string
	starRef := *w.star.ProfileRef
	if p := w.profiles[starRef]; p != nil && snapshot != nil {
		root, starPick, rootErr = c.chooseProfileRoot(snapshot, w.workspace, starRef, *p, localipc.StartTurnParams{}, &w.star)
		// A rejected star can still identify a default-slot planet's driver.
		// Only the admitted choice below can supply permissions.
		if starPick != nil {
			parentModel = starPick.selected().Model
		} else if len(p.Fallbacks) == 0 {
			parentModel = profileModel(snapshot, *p, "", w.star.Model)
		}
	}
	result = localipc.WorkflowPreflightResult{Ref: params.Ref, Basis: basis}
	for _, n := range w.graph.Nodes {
		if err := c.templateReadError(ctx, nil); err != nil {
			return localipc.WorkflowPreflightResult{}, err
		}
		row := localipc.WorkflowNodePreflight{NodeID: n.NodeID}
		if n.Kind == workflow.HumanGate {
			row.State, row.Reason = "conditional", "human_approval_required"
		} else if p := w.profiles[*n.ProfileRef]; p == nil {
			row.State, row.Reason = "blocked", string(driver.ProfileConflict)
		} else {
			if n.Kind == workflow.Star {
				n = w.star
			}
			var pick *profileCandidate
			var check error
			switch {
			case snapshot == nil:
				check = localipc.CommandError("config_error")
			case n.Kind == workflow.Star:
				row.State, row.Reason, check = "allowed", "supported", rootErr
				pick = starPick
			default:
				row.State = "conditional"
				if root.spec.Selection.Driver == "" {
					row.Reason = "parent_call_required"
					pick, check = c.checkUnparentedProfile(snapshot, w.workspace, *p, parentModel, &n)
				} else {
					pick, _, check = c.firstProfileCandidate(snapshot, w.workspace, *p, parentModel, n.Model)
					if check == nil {
						_, row.Reason, check = c.preflightPlanet(snapshot, root, w.workspace, n, *p, pick)
					}
				}
			}
			if pick != nil {
				row.Driver = pick.selected().Driver
			} else if len(p.Fallbacks) == 0 {
				row.Driver = c.workflowDriver(snapshot, *p, parentModel, n.Model)
			}
			if check != nil {
				var code localipc.CommandError
				if !errors.As(check, &code) {
					errors.As(selectionFailure(check), &code)
				}
				if code == "engine_error" {
					return localipc.WorkflowPreflightResult{}, errStorage
				}
				row.State, row.Reason = "blocked", string(code)
			}
		}
		result.Nodes = append(result.Nodes, row)
	}
	return result, c.templateReadError(ctx, nil)
}

// Project the driver independently of admission so a rejected mode, role or
// modality still identifies the backend. Never echo an untrusted driver name.
func (c *Core) workflowDriver(snapshot *providerconfig.Snapshot, p agentprofile.ProfileV1, parentModel, override string) string {
	if snapshot != nil {
		model := profileModel(snapshot, p, parentModel, override)
		if id, err := snapshot.ModelDriver(model); err == nil {
			return id
		}
	}
	return c.drivers[p.Binding.Driver].id
}

func (c *Core) preflightPlanet(snapshot *providerconfig.Snapshot, root rootChoice, workspace string, n workflow.Node, p agentprofile.ProfileV1, candidate *profileCandidate) (childChoice, string, error) {
	// Check one new edge against the admitted root ceiling. Actual rule
	// delivery and a live parent lease are still required at dispatch.
	parent := childParent{
		workspace: workspace, candidate: candidate,
		selection: root.spec.Selection, adapter: root.adapter, limits: root.limits,
		nodes: 1, rulesReady: true, limitedSteps: root.budget.LimitedSteps,
		workflow: true, workflowModel: root.spec.Selection.Model,
	}
	req := NodeSpec{Selection: driver.Selection{Model: n.Model}}
	choice, err := c.prepareChild(snapshot, parent, req, taskNode{}, "", &p)
	if err != nil {
		return childChoice{}, "", err
	}
	selected := choice.binding.selection
	if err := c.checkWorkflowMedia(snapshot, selected, &p, n); err != nil {
		return choice, "", err
	}
	if choice.mode == isolateWorktree {
		// Reject known nesting and missing Git roots without running Git.
		// The checkout, commit and its own project rules remain unverified.
		nested, err := c.inManagedWorktree(workspace)
		if err != nil {
			return choice, "", errWorktreeRoot
		}
		if nested {
			return choice, "", driver.WorktreeNested
		}
		entry, err := os.Lstat(filepath.Join(workspace, ".git"))
		if err != nil || !entry.IsDir() && !entry.Mode().IsRegular() {
			return choice, "", errWorktreeRepository
		}
		return choice, "worktree_check_required", nil
	}
	_, err = c.resolveProfileRules(workspace, selected, choice.adapter.kind, *n.ProfileRef, p.InitialPrompt)
	return choice, "parent_call_required", err
}
