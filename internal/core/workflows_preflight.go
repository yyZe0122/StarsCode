package core

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

type resolvedWorkflow struct {
	workspace      string
	workspaceID    string
	ref            workflow.Ref
	mainModel      string
	intents        map[string]string
	share          bool
	reviewOnly     bool // preview an unshared template without freezing its automatic router
	includeBudget  bool // read-only projection, outside the permission plan
	promptLanguage promptlang.Language
	graph          workflow.WorkflowV1
	star           workflow.Node
	profiles       map[driver.ProfileRef]*agentprofile.ProfileV1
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
	w := resolvedWorkflow{workspace: workspace, graph: graph, ref: ref, mainModel: mainModel, profiles: make(map[driver.ProfileRef]*agentprofile.ProfileV1)}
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
	w.promptLanguage = params.PromptLanguage
	w.includeBudget = params.IncludeBudget
	if err != nil && !errors.Is(err, driver.ProfileConflict) {
		return result, err
	}
	if err := w.setPermissions(params.PermissionIntents, params.ShareTaskReports, params.ReviewSharing); err != nil {
		return result, err
	}
	if err := w.checkAccess(profileAccess{noCandidates: params.NoProfileCandidates, noAntigravity: true}); err != nil {
		return result, err
	}
	snapshot, basis, configErr := c.preflightInputs()
	roots, nodes, err := c.workflowRoots(ctx, snapshot, w)
	result.Nodes = nodes
	if err != nil && result.Nodes == nil {
		return localipc.WorkflowPreflightResult{}, err
	}
	if len(roots) > 0 && roots[0].grants != nil {
		graph, _, err := w.execution(roots[0])
		if err != nil {
			return localipc.WorkflowPreflightResult{}, err
		}
		result.PermissionPlan = roots[0].grants.plan(w, graph, roots[0])
	}
	if f := knownFailure(configErr); f != nil {
		for i := range result.Nodes {
			if result.Nodes[i].Reason == "config_error" {
				result.Nodes[i].Failure = f
			}
		}
	}
	result.Ref, result.Basis = params.Ref, basis
	return result, c.templateReadError(ctx, nil)
}

// A viable supervisor must be able to delegate every node under its own
// effective policy. Keep one coherent graph for diagnostics, never combine
// successful rows from different parents into a fictitious approval.
func (c *Core) workflowRoots(ctx context.Context, snapshot *providerconfig.Snapshot, w resolvedWorkflow) ([]rootChoice, []localipc.WorkflowNodePreflight, error) {
	var roots []rootChoice
	var starPick *profileCandidate
	var rootErr error
	starRef := *w.star.ProfileRef
	if p := w.profiles[starRef]; p != nil && snapshot != nil {
		roots, starPick, rootErr = c.profileRoots(ctx, snapshot, w.workspace, starRef, *p, localipc.StartTurnParams{PromptLanguage: w.promptLanguage}, &w)
	}
	if len(roots) == 0 {
		// Still diagnose independent nodes when the star cannot be admitted.
		roots = []rootChoice{{spec: driver.TurnSpec{PromptLanguage: w.promptLanguage}}}
	}
	var valid []rootChoice
	var report []localipc.WorkflowNodePreflight
	var failure error
	for _, root := range roots {
		root.spec.WorkflowStar = true
		if w.intents != nil {
			root.grants = &workflowPermissions{Version: workflowPermissionVersion, Domain: c.workflowPermissionDomain(), MainModel: w.mainModel, Share: w.share}
		}
		rows, models, err := c.workflowNodes(ctx, snapshot, w, root, starPick, rootErr)
		if rows == nil {
			return nil, nil, err
		}
		if report == nil {
			report, failure = rows, err
		}
		if err == nil {
			root.planets = models
			if root.grants != nil && !w.reviewOnly {
				if root.adapter.caps.Workflow == driver.WorkflowScoped &&
					workflowDelta(recordProfile(starRef, *w.profiles[starRef]), root.spec.Selection.Permission) != 0 &&
					!slices.ContainsFunc(models, func(m workflowPlanetModel) bool {
						return c.drivers[m.Driver].caps.Workflow == driver.WorkflowRequiresMutating
					}) {
					continue
				}
				// Bind the one displayed combination. The router and its
				// fallback must not change the recipients after confirmation.
				if !root.grants.expands() {
					return []rootChoice{root}, rows, nil
				}
				if len(valid) != 0 {
					continue
				}
			}
			if len(valid) == 0 {
				report = rows
			}
			valid = append(valid, root)
		}
	}
	if len(valid) != 0 {
		return valid, report, nil
	}
	return nil, report, failure
}

func (c *Core) workflowNodes(ctx context.Context, snapshot *providerconfig.Snapshot, w resolvedWorkflow, root rootChoice, starPick *profileCandidate, rootErr error) ([]localipc.WorkflowNodePreflight, []workflowPlanetModel, error) {
	parentModel := root.spec.Selection.Model
	if parentModel != "" {
		starPick = root.evidence.Candidate
	} else if starPick != nil {
		parentModel = starPick.selected().Model
	} else if p := w.profiles[*w.star.ProfileRef]; p != nil && snapshot != nil && len(p.Fallbacks) == 0 {
		parentModel = profileModel(snapshot, *p, "", w.star.Model)
	}
	var rows []localipc.WorkflowNodePreflight
	var models []workflowPlanetModel
	failure := rootErr
	delegation := workflowDelegationReason(snapshot, root)
	for _, n := range w.graph.Nodes {
		if err := c.templateReadError(ctx, nil); err != nil {
			return nil, nil, err
		}
		row := localipc.WorkflowNodePreflight{NodeID: n.NodeID}
		if n.Kind == workflow.HumanGate {
			row.State, row.Reason = "conditional", "human_approval_required"
		} else if p := w.profiles[*n.ProfileRef]; p == nil {
			row.State, row.Reason = "blocked", string(driver.ProfileConflict)
			failure = localipc.CommandError(driver.ProfileConflict)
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
				root.grants.add(n, *p, w.intents[n.NodeID], root.spec.Selection, root.evidence)
				row.State, row.Reason, check = "allowed", "supported", rootErr
				pick = starPick
				if check == nil {
					check = root.spec.CheckHostTools(root.adapter.caps)
				}
			case root.spec.Selection.Driver == "":
				row.State, row.Reason = "conditional", "parent_call_required"
				pick, check = c.checkUnparentedProfile(ctx, snapshot, w.workspace, *p, parentModel, &n, w.intents[n.NodeID])
			default:
				row.State = "conditional"
				var choice childChoice
				pick, choice, row.Reason, check = c.workflowPlanetCandidate(ctx, snapshot, w, root, n, *p)
				if check == nil {
					models = append(models, planetModel(n.NodeID, choice))
					root.grants.add(n, *p, w.intents[n.NodeID], choice.binding.selection, choice.evidence)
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
					return nil, nil, errStorage
				}
				row.State, row.Reason = "blocked", string(code)
				row.Failure = knownFailure(check)
				if n.Kind == workflow.Planet && delegation != "" && pick != nil {
					switch driver.SelectionError(code) {
					case driver.PermissionEscalation, driver.TreeDepthLimit, driver.TreeNodeLimit:
						row.Reason = c.blockedPlanetReason(snapshot, root, n, workflowExecutionProfile(*p, w.intents[n.NodeID], c.drivers[pick.selected().Driver].caps.Workflow), pick)
					}
				}
				if failure == nil {
					failure = publicFailure(code, check)
				}
			}
			// Node quota is enforced on the first child, not on root
			// admission. Explain it here without changing failure.
			if n.Kind == workflow.Star && delegation != "" {
				row.State, row.Reason = "blocked", delegation
			}
			if w.includeBudget && row.State != "blocked" {
				row.Budget = candidateBudget(snapshot, pick)
			}
		}
		rows = append(rows, row)
	}
	return rows, models, failure
}

// Explain the effective Task bit on this candidate, not on the first model
// in the catalog. A rejected root retains its own admission error.
func workflowDelegationReason(snapshot *providerconfig.Snapshot, root rootChoice) string {
	switch {
	case root.spec.Selection.Driver == "":
		return ""
	case !root.adapter.caps.CanSupervise():
		return "host_tasks_unsupported"
	case !snapshot.Chat.TaskEnabled():
		return "task_disabled"
	case root.limits.MaxDepth == 0:
		return string(driver.TreeDepthLimit)
	case root.spec.Selection.Permission&driver.Task == 0:
		return "star_task_missing"
	case root.limits.MaxTreeNodes <= 1:
		return string(driver.TreeNodeLimit)
	}
	return ""
}

// The delegation gate precedes child permission and media checks. Diagnose
// those on the same failed pick, without granting Task or trying another
// model. This result never enters admission or the frozen bindings.
func (c *Core) blockedPlanetReason(snapshot *providerconfig.Snapshot, root rootChoice, n workflow.Node, p agentprofile.ProfileV1, pick *profileCandidate) string {
	selected := pick.selection(p)
	_, adapter, err := c.selectChild(snapshot, NodeSpec{Selection: selected}, root.spec.Selection, taskNode{})
	if err != nil || !adapter.caps.CanRunPlanet() || root.spec.RequireApproval && !adapter.caps.InheritedApproval {
		return string(driver.PermissionUnsupported)
	}
	ancestor := root.spec.Selection
	ancestor.Permission &= p.Permissions() &^ driver.Task
	selected, err = c.chooseChild(snapshot, adapter, NodeSpec{Selection: selected}, selected, ancestor, taskNode{}, "",
		root.limits.MaxDepth == 1, p.Worktree == agentprofile.Isolated)
	if err == nil && root.spec.RequireApproval && adapter.kind == nativeDriver {
		err = c.requireNativeApproval(&selected)
	}
	if err == nil {
		err = c.checkWorkflowMedia(snapshot, selected, &p, n)
	}
	if err != nil {
		var code localipc.CommandError
		if errors.As(selectionFailure(err), &code) && code != "engine_error" {
			return string(code)
		}
	}
	return "parent_delegation_blocked"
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

func (c *Core) workflowPlanetCandidate(ctx context.Context, snapshot *providerconfig.Snapshot, w resolvedWorkflow, root rootChoice, n workflow.Node, p agentprofile.ProfileV1) (*profileCandidate, childChoice, string, error) {
	var choice, fallback childChoice
	var reason, fallbackReason string
	intent := w.intents[n.NodeID]
	pick, err := c.preflightPlanetCandidate(ctx, snapshot, w.workspace, p, root.spec.Selection.Model, n.Model, intent, func(candidate *profileCandidate) error {
		var err error
		choice, reason, err = c.preflightPlanet(snapshot, root, w.workspace, n, p, candidate, intent)
		if err == nil && intent != "" && n.Model == "" && p.Binding.Slot == agentprofile.DefaultSlot &&
			workflowDelta(recordProfile(*n.ProfileRef, p), choice.binding.selection.Permission) != 0 {
			if fallback.evidence.Candidate == nil {
				fallback, fallbackReason = choice, reason
			}
			// Continue in preference order looking for an in-scope target.
			return driver.PermissionEscalation
		}
		return err
	})
	if err != nil && fallback.evidence.Candidate != nil && ctx.Err() == nil {
		return fallback.evidence.Candidate, fallback, fallbackReason, nil
	}
	return pick, choice, reason, err
}

func (c *Core) preflightPlanet(snapshot *providerconfig.Snapshot, root rootChoice, workspace string, n workflow.Node, original agentprofile.ProfileV1, candidate *profileCandidate, intent string) (childChoice, string, error) {
	p := workflowExecutionProfile(original, intent, c.drivers[candidate.selected().Driver].caps.Workflow)
	// Check one new edge against the admitted root ceiling. Actual rule
	// delivery and a live parent lease are still required at dispatch.
	parent := childParent{
		workspace: workspace, candidate: candidate,
		selection: root.spec.Selection, adapter: root.adapter, limits: root.limits,
		nodes: 1, rulesReady: true,
		workflow: true, workflowModel: root.spec.Selection.Model, requireApproval: root.spec.RequireApproval,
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
	// Compare only effects the planet could otherwise use. A workflow
	// planet never delegates, and plan, isolation and global settings
	// restrict it independently of its parent.
	requested := p.Permissions() & driver.MutatingEffects & providerconfig.EffectPermissions(snapshot.Chat, snapshot.MCP)
	if p.Mode == driver.Plan || p.Role == driver.RoleExplore {
		requested = 0
	}
	reason := "parent_call_required"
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
		requested &^= driver.WorktreeForbiddenEffects
		reason = "worktree_check_required"
	} else {
		selected.Role = original.Role
		_, err = c.resolveProfileRules(root.spec.PromptLanguage, workspace, selected, choice.adapter.kind, *n.ProfileRef, p.InitialPrompt)
	}
	if requested&^parent.selection.Permission != 0 {
		reason = "parent_permission_narrowed"
	}
	return choice, reason, err
}
