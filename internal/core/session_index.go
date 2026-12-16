package core

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type indexedWorkspace struct {
	path      string
	treeCount int
	updatedAt time.Time
}

type indexedSession struct {
	session.TreeSummary
	headSeq   int64
	input     *inputRecord
	workspace sessionWorkspace
}

// The key is derived from the verified directory identity, never its spelling.
func workspaceKey(id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
}

func (c *Core) indexWorkspaces(ctx context.Context) (map[string]indexedWorkspace, bool, error) {
	if !c.beginActivity() {
		return nil, false, errClosing
	}
	defer c.endActivity()

	groups := make(map[string]indexedWorkspace)
	partial, err := c.scanSessionIndex(ctx, func(path string, _ os.FileInfo, id string, tree indexedSession) {
		key := workspaceKey(id)
		group := groups[key]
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
	return groups, partial, nil
}

func (c *Core) indexSessions(ctx context.Context, workspace string) ([]indexedSession, bool, error) {
	if !c.beginActivity() {
		return nil, false, errClosing
	}
	defer c.endActivity()

	_, info, id, err := resolveWorkspace(workspace)
	if err != nil {
		return nil, false, commandError(errInvalidWorkspace, err)
	}
	trees := make([]indexedSession, 0)
	partial, err := c.scanSessionIndex(ctx, func(_ string, actual os.FileInfo, actualID string, tree indexedSession) {
		if id == actualID && os.SameFile(info, actual) {
			tree.workspace = sessionWorkspace{info, id}
			trees = append(trees, tree)
		}
	})
	if err != nil {
		return nil, false, err
	}
	return trees, partial, nil
}

// Both queries classify corruption against the full set of verified roots.
// Keep only the current root's identity and input description between the
// two callbacks. Neither the first payload nor any private text is collected.
func (c *Core) scanSessionIndex(ctx context.Context, visit func(string, os.FileInfo, string, indexedSession)) (bool, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	var path, id string
	var info os.FileInfo
	var input *inputRecord
	partial, err := c.log.ScanTreeHeads(ctx, func(treeID string, first session.TreeEvent) (bool, error) {
		if first.Type != runStarted {
			return false, nil
		}
		start, err := decodeFirstRoot(first, c.history)
		if err != nil {
			return false, err
		}
		if start.Selection.Driver == driver.NativeID && start.Selection.BackendRef != treeID {
			return false, errors.New("invalid initial native root binding")
		}
		if err := start.checkRootInput(treeID, first.Seq); err != nil {
			return false, err
		}
		path, info, id, err = resolveWorkspace(start.Workspace)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			if current, statErr := os.Stat(start.Workspace); statErr == nil && !current.IsDir() {
				return false, nil
			}
			return false, err
		}
		input = start.Input
		return start.WorkspaceID == id, nil
	}, func(summary session.TreeSummary, headSeq int64) {
		visit(path, info, id, indexedSession{TreeSummary: summary, headSeq: headSeq, input: input})
	})
	if c.life.Err() != nil {
		return false, errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return false, cause
	}
	if err != nil {
		return false, commandError(errStorage, err)
	}
	return partial, nil
}
