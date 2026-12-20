package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"encoding/json"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type indexedWorkspace struct {
	project   localipc.WorkspaceProject
	path      string
	treeCount int
	updatedAt time.Time
}

type indexedSession struct {
	session.TreeSummary
	headSeq       int64
	title, pinned string
	index         treeIndex
	input         *inputRecord
	readScope     historyWorkspace
}

// The key is derived from the verified directory identity, never its spelling.
func workspaceKey(id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
}

func (w historyWorkspace) indexKey() string {
	// A removed directory's inode can be reused by a future checkout.
	if w.worktree.Status == session.RootWorktreeCleaned {
		return workspaceKey("cleaned:" + w.worktree.ID)
	}
	return workspaceKey(w.id)
}

func worktreeProject(m session.RootWorktree) localipc.WorkspaceProject {
	return localipc.WorkspaceProject{ProjectRoot: m.ProjectRoot, ProjectID: m.ProjectKey, Branch: m.Branch, WorktreeID: m.ID,
		WorktreeState: m.Status, BaseRef: m.BaseRef, BaseOID: m.BaseOID}
}

// HEAD is only a display hint. Do not execute Git, follow a redirected
// .git, or traverse into another repository during a session index read.
func mainProject(path, key string) localipc.WorkspaceProject {
	p := localipc.WorkspaceProject{ProjectRoot: path, ProjectID: key}
	dir := filepath.Join(path, ".git")
	if info, err := os.Lstat(dir); err == nil && info.IsDir() && !diffRedirected(info) {
		if head, err := readGitFile(filepath.Join(dir, "HEAD")); err == nil {
			if branch, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok && localipc.ValidGitBranch(branch) {
				p.Branch = branch
			}
		}
	}
	return p
}

func (c *Core) indexWorkspaces(ctx context.Context) (map[string]indexedWorkspace, bool, error) {
	if !c.beginActivity() {
		return nil, false, errClosing
	}
	defer c.endActivity()

	groups := make(map[string]indexedWorkspace)
	partial, err := c.scanIndexedRoots(ctx, func(tree indexedSession) {
		w := tree.readScope
		path, key := w.path, w.indexKey()
		group := groups[key]
		if w.worktree.ID != "" {
			group.project = worktreeProject(w.worktree)
		}
		if group.treeCount == 0 || path < group.path {
			group.path = path
		}
		if group.treeCount == 0 || tree.UpdatedAt.After(group.updatedAt) {
			group.updatedAt = tree.UpdatedAt
		}
		group.treeCount++
		groups[key] = group
	})
	if err != nil {
		return nil, false, err
	}
	if partial && len(groups) == 0 {
		return nil, false, errStorage
	}
	return groups, partial, nil
}

func (c *Core) readIndex(row session.TreeRow) (treeIndex, error) {
	var x treeIndex
	if !idPattern.MatchString(row.TreeID) || row.WorkspaceKey != workspaceKey(row.WorkspaceID) || json.Unmarshal(row.Summary, &x) != nil || !idPattern.MatchString(x.FirstRun) || x.FirstDriver != "" && !c.history[x.FirstDriver].validReference(x.FirstRef) {
		return treeIndex{}, session.ErrTreeCorrupt
	}
	if ref := x.Input; ref != nil && (!ref.Valid() || ref.TreeID != row.TreeID || ref.RunID != x.FirstRun || ref.TaskID != row.TreeID || ref.AdmissionSeq != 1) {
		return treeIndex{}, session.ErrTreeCorrupt
	}
	return x, nil
}

func (c *Core) indexedTree(row session.TreeRow) (indexedSession, error) {
	var tree indexedSession
	w, err := c.historyWorkspace(row.Workspace)
	if err != nil {
		return tree, os.ErrNotExist
	}
	if row.WorkspaceID != w.id {
		return tree, os.ErrNotExist
	}
	tree.index, err = c.readIndex(row)
	if err != nil {
		return tree, err
	}
	tree.TreeID, tree.headSeq, tree.readScope = row.TreeID, row.HeadSeq, w
	tree.UpdatedAt, err = time.Parse(time.RFC3339Nano, row.UpdatedAt)
	if row.ArchivedAt != "" {
		tree.LastType = rootArchived
	}
	tree.title, tree.pinned = row.Title, row.PinnedAt
	if ref := tree.index.Input; ref != nil {
		tree.input = &inputRecord{Kind: inputUser, State: inputRecorded, Ref: ref}
	}
	return tree, err
}

func (c *Core) sessionPage(ctx context.Context, p localipc.ListSessionsParams, limit int) ([]indexedSession, bool, error) {
	w, err := c.historyWorkspace(p.Workspace)
	if err != nil {
		return nil, false, commandError(errInvalidWorkspace, err)
	}
	var trees []indexedSession
	partial := false
	after := p.AfterID
	for len(trees) < limit {
		n := limit - len(trees)
		page, err := c.log.Database().ListTrees(ctx, workspaceKey(w.id), p.Archived, after, n)
		if err != nil {
			return nil, false, c.indexPageError(ctx, err)
		}
		for _, row := range page {
			after = row.TreeID
			tree, err := c.indexedTree(row)
			if err != nil {
				partial = partial || !errors.Is(err, os.ErrNotExist)
				continue
			}
			if tree.readScope.worktree.ID == w.worktree.ID && w.matches(row.Workspace, row.WorkspaceID) {
				trees = append(trees, tree)
			}
		}
		if len(page) < n {
			break
		}
	}
	if partial && len(trees) == 0 {
		return nil, false, errStorage
	}
	return trees, partial, nil
}

func (c *Core) scanIndexedRoots(ctx context.Context, visit func(indexedSession)) (bool, error) {
	after := ""
	partial := false
	for {
		page, err := c.log.Database().ListAllTrees(ctx, after, 128)
		if err != nil {
			return false, c.indexPageError(ctx, err)
		}
		for _, row := range page {
			if err := c.indexPageError(ctx, nil); err != nil {
				return false, err
			}
			after = row.TreeID
			tree, err := c.indexedTree(row)
			if err != nil {
				partial = partial || !errors.Is(err, os.ErrNotExist)
				continue
			}
			visit(tree)
		}
		if len(page) < 128 {
			return partial, nil
		}
	}
}
