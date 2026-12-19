package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/platform/pathsecurity"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

var errRootNoBranches = errors.New("Git repository has no local branches with commits")
var errRootIDConflict = errors.New("root worktree creation ID was already used for another request")

func rootWorktreeCommandError(err error) error {
	switch {
	case errors.Is(err, ErrRootWorktreeCleaned):
		return commandError("worktree_cleaned", err)
	case errors.Is(err, ErrRootWorktreeBusy):
		return commandError("worktree_busy", err)
	case errors.Is(err, ErrRootWorktreeDirty):
		return commandError("worktree_dirty", err)
	case errors.Is(err, ErrRootWorktreeIdentity):
		return commandError("worktree_changed", err)
	case errors.Is(err, ErrRootWorktreeBaseChanged):
		return commandError("worktree_base_changed", err)
	case errors.Is(err, errRootNoBranches):
		return commandError("worktree_no_branches", err)
	case errors.Is(err, errRootIDConflict):
		return commandError("request_id_conflict", err)
	case errors.Is(err, session.ErrRootWorktreeUnavailable), errors.Is(err, os.ErrNotExist):
		return commandError(errStorage, err)
	}
	return err
}

func (c *Core) RootWorktreeBranches(ctx context.Context, p localipc.RootWorktreeBranchesParams) (localipc.RootWorktreeBranchesResult, error) {
	refs, err := workspaceGitQuery(ctx, c, func(ctx context.Context) (RootWorktreeBranches, error) {
		return c.ListRootWorktreeBranches(ctx, p.ProjectRoot)
	})
	if err != nil {
		return localipc.RootWorktreeBranchesResult{}, rootWorktreeCommandError(err)
	}
	out := localipc.RootWorktreeListing{ProjectRoot: refs.ProjectRoot, ProjectID: refs.ProjectKey, ProjectToken: refs.ProjectToken,
		HeadRef: refs.HeadRef, HeadOID: refs.HeadOID, DefaultRef: refs.DefaultRef}
	for _, b := range refs.Branches {
		out.Branches = append(out.Branches, localipc.RootWorktreeBranch(b))
	}
	return localipc.RootWorktreeBranchesResult{Listing: out}, nil
}

func rootWorktreeReceipt(m session.RootWorktree) localipc.RootWorktreeCreateResult {
	return localipc.RootWorktreeCreateResult{Created: localipc.RootWorktreeCreated{WorktreeID: m.ID, Workspace: m.Directory, Branch: m.Branch}}
}

func (c *Core) RootWorktreeCreate(p localipc.RootWorktreeCreateParams) (localipc.RootWorktreeCreateResult, error) {
	if c.ephemeral {
		return localipc.RootWorktreeCreateResult{}, localipc.CommandError("unsupported_command")
	}
	if !c.beginActivity() {
		return localipc.RootWorktreeCreateResult{}, errClosing
	}
	defer c.endActivity()
	m, err := c.CreateRootWorktree(c.life, RootWorktreeCreate{ID: p.WorktreeID, ProjectRoot: p.ProjectRoot, ProjectToken: p.ProjectToken,
		BaseRef: p.BaseRef, BaseOID: p.BaseOID, Name: p.Name})
	return rootWorktreeReceipt(m), rootWorktreeCommandError(err)
}

func (c *Core) RootWorktreeDiff(ctx context.Context, p localipc.RootWorktreeDiffParams) (localipc.RootWorktreeDiffResult, error) {
	page, err := workspaceGitQuery(ctx, c, func(ctx context.Context) (localipc.RootWorktreeDiffPage, error) {
		var out localipc.RootWorktreeDiffPage
		m, err := c.RootWorktrees().Load(p.WorktreeID)
		if err != nil {
			return out, err
		}
		diff, err := c.ComputeRootWorktreeDiff(ctx, p.WorktreeID, CheckpointDiffQuery{Offset: p.Offset, EntryID: p.EntryID})
		if err != nil {
			return out, err
		}
		out = localipc.RootWorktreeDiffPage{WorktreeID: m.ID, BaseOID: m.BaseOID, Offset: p.Offset, NextOffset: diff.NextOffset, Preview: diff.Preview,
			Entries: make([]localipc.DiffEntry, len(diff.Entries))}
		for i, e := range diff.Entries {
			out.Entries[i] = e.DiffEntry
		}
		return out, nil
	})
	return localipc.RootWorktreeDiffResult{Diff: page}, rootWorktreeCommandError(err)
}

func (c *Core) RootWorktreeClean(p localipc.RootWorktreeCleanParams) (localipc.RootWorktreeCleanResult, error) {
	var out localipc.RootWorktreeCleanResult
	if c.ephemeral {
		return out, localipc.CommandError("unsupported_command")
	}
	if !c.beginActivity() {
		return out, errClosing
	}
	defer c.endActivity()
	if err := c.removeRootCheckout(c.life, p.WorktreeID, nil); err != nil {
		return out, rootWorktreeCommandError(err)
	}
	out.Cleaned = localipc.RootWorktreeCleaned{WorktreeID: p.WorktreeID, WorktreeState: session.RootWorktreeCleaned}
	return out, nil
}

// A lease exists while a turn is preparing or retiring, even when the turn
// is not yet (or no longer) in c.turns. Do not wait on the turn's tree lock.
func (c *Core) activeRootWorktree(m session.RootWorktree) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, tree := range c.trees {
		if r := tree.lease.Load(); r != nil && (r.workspaceID == m.DirectoryID || pathsecurity.Contains(m.Directory, r.workspace)) {
			return true
		}
	}
	for _, w := range c.workspaces {
		if w.users != 0 && pathsecurity.Contains(m.Directory, w.path) {
			return true
		}
	}
	return false
}

// Keep the reservation through publication of the cleanup receipt, or
// through acquisition of a turn lease. No filesystem work holds Core.mu.
func (c *Core) reserveRootWorktree(id string, remove bool) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rootAdmissions == nil {
		c.rootAdmissions = make(map[string]int)
	}
	n := c.rootAdmissions[id]
	if n < 0 || remove && n != 0 {
		return nil, ErrRootWorktreeBusy
	}
	if remove {
		c.rootAdmissions[id] = -1
	} else {
		c.rootAdmissions[id]++
	}
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.rootAdmissions[id] <= 1 {
			delete(c.rootAdmissions, id)
		} else {
			c.rootAdmissions[id]--
		}
	}, nil
}

func (c *Core) rootIDForWorkspace(path string) string {
	if c.ephemeral || !strings.Contains(strings.ToLower(path), "root-") {
		return ""
	}
	// The Windows endpoint stores a volume GUID. Git records the checkout
	// under the corresponding drive path, as in worktreeRoot().
	config, err := pathsecurity.RealPath(c.configDir)
	if err != nil {
		return ""
	}
	// ResolveExisting keeps the Win32 extended path prefix for callers
	// that used it. Match the same checkout for the admission lock.
	path = strings.TrimPrefix(path, "\\\\?\\")
	rel, err := filepath.Rel(filepath.Join(config, "platform", "v2", "worktrees"), path)
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	id, ok := strings.CutPrefix(strings.ToLower(first), "root-")
	if !ok || !idPattern.MatchString(id) {
		return ""
	}
	return id
}

func (c *Core) admitRootWorkspace(path string) (func(), error) {
	id := c.rootIDForWorkspace(path)
	if id == "" {
		return nil, nil
	}
	release, err := c.reserveRootWorktree(id, false)
	if err != nil {
		return nil, commandError(errRunBusy, err)
	}
	m, err := c.ResolveRootWorktree(c.life, id)
	if err != nil || !pathsecurity.Contains(m.Directory, path) {
		release()
		if errors.Is(err, ErrRootWorktreeCleaned) {
			return nil, rootWorktreeCommandError(err)
		}
		return nil, commandError(errInvalidWorkspace, ErrRootWorktreeIdentity)
	}
	return release, nil
}
