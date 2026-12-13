package core

import (
	"context"
	"errors"
	"os"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const (
	errHeadConflict = localipc.CommandError("head_conflict")
	errInvalidTitle = localipc.CommandError("invalid_title")
)

// RenameRoot runs under the Core lifetime once IPC has accepted the write.
func (c *Core) RenameRoot(_ context.Context, p localipc.RenameRootParams) error {
	return c.withSessionTree(p.Workspace, p.TreeID, func(t *turnTree, w sessionWorkspace) error {
		if err := c.checkIdleRoot(t, w, p.BaseHeadSeq); err != nil {
			return err
		}
		if !localipc.ValidSessionTitle(p.Title) || c.shouldWithholdInput(p.Title) {
			return errInvalidTitle
		}
		err := c.commit(c.life, t, rootRenamed, renameRecord{Title: p.Title})
		if err == context.Canceled {
			return errClosing
		}
		return err
	})
}

type sessionWorkspace struct {
	info os.FileInfo
	id   string
}

func (w sessionWorkspace) matches(path, id string) bool {
	return id == w.id && workspaceMatches(path, w.info, w.id)
}

// Pin the same tree as claim. An existing lease can be busy preparing or
// retiring a run while holding t.mu, even when the committed root is idle.
func (c *Core) withSessionTree(workspace, treeID string, change func(*turnTree, sessionWorkspace) error) error {
	if !c.beginActivity() {
		return errClosing
	}
	defer c.endActivity()
	_, info, id, err := resolveWorkspace(workspace)
	if err != nil {
		return errInvalidWorkspace
	}
	if !idPattern.MatchString(treeID) {
		return errNotFound
	}
	w := sessionWorkspace{info, id}
	t := c.tree(treeID)
	defer c.releaseTree(t)
	checkLease := func() error {
		if r := t.lease.Load(); r != nil {
			if !w.matches(r.workspace, r.workspaceID) {
				return errNotFound
			}
			return errRunBusy
		}
		return nil
	}
	if err := checkLease(); err != nil {
		return err
	}
	if !t.mu.lockUntil(c.life) {
		return errClosing
	}
	defer t.mu.Unlock()
	if c.life.Err() != nil {
		return errClosing
	}
	if err := checkLease(); err != nil {
		return err
	}
	return change(t, w)
}

// The caller holds t.mu through the change. Keep the live-root check separate
// so a removed tree's pending cleanup can be examined under the same lock.
func (c *Core) checkIdleRoot(t *turnTree, w sessionWorkspace, base int64) error {
	if s := t.state; s != nil && s.view.Seq != 0 {
		if !w.matches(s.workspace, s.workspaceID) {
			return errNotFound
		}
	} else if err := c.matchFirstHistoryEvent(c.life, t.id, w.matches); err != nil {
		if c.life.Err() != nil {
			return errClosing
		}
		return err
	}
	if t.problem != nil {
		return t.problem
	}
	_, err := c.syncTreeChecked(c.life, t, w.matches, func(state *treeState) error {
		if state.active != "" {
			return errRunUnresolved
		}
		if state.view.Seq != base {
			return errHeadConflict
		}
		return nil
	})
	if c.life.Err() != nil {
		return errClosing
	}
	if errors.Is(err, errUnsupportedTree) {
		return errNotFound
	}
	return err
}
