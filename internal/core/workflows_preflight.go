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

// A successful resolution contains every exact template needed for a new
// instance. Only preflight consumes partial results on ProfileConflict.
func (c *Core) resolveWorkflow(ctx context.Context, workspace string, ref workflow.Ref) (resolvedWorkflow, error) {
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
			w.star = n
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
	w, err := c.resolveWorkflow(ctx, params.Workspace, params.Ref)
	if err != nil && !errors.Is(err, driver.ProfileConflict) {
		return result, err
	}
	snapshot, basis := c.preflightSnapshot()
	// Node order is canonical by ID. Resolve the star first, even when it
	// follows its planets, and never invent an all-effects parent.
	var root rootChoice
	var rootErr error
	var parentModel string
	starRef := *w.star.ProfileRef
	if p := w.profiles[starRef]; p != nil && snapshot != nil {
		root, rootErr = c.chooseProfileRoot(snapshot, w.workspace, starRef, *p, localipc.StartTurnParams{}, &w.star)
		// A rejected star can still identify a default-slot planet's driver.
		// Only the admitted choice below can supply permissions.
		parentModel = cmp.Or(root.spec.Selection.Model, p.Binding.Model, snapshot.Main)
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
			row.Driver = c.workflowDriver(snapshot, *p, parentModel)
			var check error
			switch {
			case snapshot == nil:
				check = localipc.CommandError("config_error")
			case n.Kind == workflow.Star:
				row.State, row.Reason, check = "allowed", "supported", rootErr
			default:
				row.State = "conditional"
				if root.spec.Selection.Driver == "" {
					row.Reason = "parent_call_required"
					check = c.checkUnparentedProfile(snapshot, *p, parentModel, &n)
				} else {
					row.Reason, check = c.preflightPlanet(snapshot, root, w.workspace, n, *p)
				}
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
func (c *Core) workflowDriver(snapshot *providerconfig.Snapshot, p agentprofile.ProfileV1, parentModel string) string {
	if snapshot != nil {
		model := p.Binding.Model
		if p.Binding.Slot == agentprofile.DefaultSlot {
			model = snapshot.Main
			if p.Kind == agentprofile.Planet {
				model = snapshot.TaskModel(parentModel, p.Role)
			}
		}
		if id, err := snapshot.ModelDriver(model); err == nil {
			return id
		}
	}
	return c.drivers[p.Binding.Driver].id
}

func (c *Core) preflightPlanet(snapshot *providerconfig.Snapshot, root rootChoice, workspace string, n workflow.Node, p agentprofile.ProfileV1) (string, error) {
	// Check one new edge against the admitted root ceiling. Actual rule
	// delivery and a live parent lease are still required at dispatch.
	parent := childParent{
		selection: root.spec.Selection, adapter: root.adapter, limits: root.limits,
		nodes: 1, rulesReady: true, limitedSteps: root.budget.LimitedSteps,
		workflow: true, workflowModel: root.spec.Selection.Model,
	}
	choice, err := c.prepareChild(snapshot, parent, NodeSpec{}, taskNode{}, "", &p)
	if err != nil {
		return "", err
	}
	if err := c.checkWorkflowMedia(snapshot, choice.binding.selection, &p, n); err != nil {
		return "", err
	}
	if choice.mode == isolateWorktree {
		// Reject known nesting and missing Git roots without running Git.
		// The checkout, commit and its own project rules remain unverified.
		nested, err := c.inManagedWorktree(workspace)
		if err != nil {
			return "", errWorktreeRoot
		}
		if nested {
			return "", driver.WorktreeNested
		}
		entry, err := os.Lstat(filepath.Join(workspace, ".git"))
		if err != nil || !entry.IsDir() && !entry.Mode().IsRegular() {
			return "", errWorktreeRepository
		}
		return "worktree_check_required", nil
	}
	_, err = c.resolveProfileRules(workspace, choice.binding.selection, choice.adapter.kind, *n.ProfileRef, p.InitialPrompt)
	return "parent_call_required", err
}
