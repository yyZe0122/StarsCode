package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// Official roots need the new selection before Open or Resume. On a fresh
// tree even the run lease does not exist yet. This grants no dispatch rights.
func (c *Core) setRootDirectory(choice *rootChoice, access profileAccess, workspaceID string, nodes int) {
	if choice.adapter.kind != officialDriver {
		return
	}
	choice.spec.Directory = c.taskDirectory(c.life, choice.snapshot, access, childParent{
		workspace: choice.spec.Workspace, workspaceID: workspaceID, selection: choice.spec.Selection,
		adapter: choice.adapter, limits: choice.limits, nodes: nodes, limitedSteps: choice.budget.LimitedSteps,
		workflow: choice.spec.WorkflowStar, requireApproval: choice.spec.RequireApproval,
	})
}

// Use the same admitted parent policy on each attempt. Never reuse a
// directory after the parent's model, driver or effective permissions change.
func (c *Core) taskDirectory(ctx context.Context, snapshot *providerconfig.Snapshot, access profileAccess, parent childParent) driver.TaskDirectory {
	if ctx.Err() != nil || parent.workflow || !parent.adapter.caps.HostTasks || parent.selection.Permission&driver.Task == 0 ||
		!snapshot.Chat.TaskEnabled() || parent.depth >= parent.limits.MaxDepth || parent.nodes >= parent.limits.MaxTreeNodes {
		return driver.TaskDirectory{}
	}
	roles := snapshot.TaskRoles()
	count := len(roles)
	roles = slices.DeleteFunc(roles, c.shouldWithholdInput)
	planets, truncated := c.taskPlanets(ctx, snapshot, access, parent)
	directory, err := driver.NewTaskDirectory(roles, snapshot.Chat.WebEnabled(), planets, truncated || len(roles) != count)
	if err != nil {
		return driver.TaskDirectory{}
	}
	return directory
}

func (c *Core) taskPlanets(ctx context.Context, snapshot *providerconfig.Snapshot, access profileAccess, parent childParent) ([]driver.TaskPlanet, bool) {
	// The tree owns profile scope even for callers in an isolated checkout.
	// Project definitions can hide a host ID, never supply a new one.
	if _, id, err := directoryInfo(parent.workspace); err != nil || id != parent.workspaceID {
		return nil, true
	}
	store, err := agentprofile.NewStore(c.configDir, parent.workspace, workspaceKey(parent.workspaceID), false,
		agentprofile.Checks{Observe: c.recordScan, Withhold: c.shouldWithholdInput})
	if err != nil {
		return nil, true
	}
	ids, err := store.HostIDs()
	if err != nil {
		return nil, true
	}
	canIsolate := sync.OnceValue(func() bool {
		// Only inspect local prerequisites. Git and checkout rules are
		// verified against the actual child at admission and launch.
		entry, err := os.Lstat(filepath.Join(parent.workspace, ".git"))
		if err != nil || !entry.IsDir() && !entry.Mode().IsRegular() {
			return false
		}
		nested, err := c.inManagedWorktree(parent.workspace)
		if err != nil || nested {
			return false
		}
		_, err = c.worktreeRoot()
		return err == nil
	})
	var planets []driver.TaskPlanet
	var truncated bool
	for i, id := range ids {
		// Bound decoding and candidate resolution to one page of host IDs.
		if i == localipc.ProfilesListLimit || len(planets) == driver.MaxTaskPlanets || ctx.Err() != nil {
			return planets, true
		}
		p, row, err := store.Get("", id)
		if err != nil {
			truncated = truncated || !errors.Is(err, agentprofile.ErrNotFound)
			continue
		}
		if row.Scope == driver.ProjectScope || p.Kind != agentprofile.Planet || p.CheckModalities() != nil ||
			access.check(p) != nil || c.shouldWithholdInput(id) || c.shouldWithholdInput(p.Role) {
			continue
		}
		ref := driver.ProfileRef{Scope: row.Scope, ProfileID: id, Revision: row.Revision}
		choice, err := c.planChild(ctx, snapshot, parent, NodeSpec{ProfileRef: &ref}, taskNode{}, "", &p)
		if err != nil || choice.mode == isolateWorktree && !canIsolate() {
			continue
		}
		planets = append(planets, driver.TaskPlanet{
			ProfileRef: ref, Role: p.Role, Mode: choice.binding.selection.Mode, Worktree: choice.mode,
			AutoModel: p.Binding.Slot == agentprofile.DefaultSlot,
		})
	}
	return planets, truncated
}
