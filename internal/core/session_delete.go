package core

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const errDeleteIncomplete = localipc.CommandError("delete_incomplete")

// DeleteRoot owns the write after acceptance, including cleanup after disconnect.
func (c *Core) DeleteRoot(command context.Context, p localipc.DeleteRootParams) error {
	// A cleaned workspace cannot start a new interactive mutation. An
	// already staged delete can still be retried using the same receipt.
	m, err := c.cleanedRootForDelete(p.Workspace)
	if err != nil {
		return errInvalidWorkspace
	}
	if m.ID != "" {
		if !idPattern.MatchString(p.TreeID) {
			return errNotFound
		}
		if !c.beginActivity() {
			return errClosing
		}
		defer c.endActivity()
		return c.finishPendingDelete(command, session.PendingDelete{TreeID: p.TreeID, WorkspaceID: m.DirectoryID, HeadSeq: p.BaseHeadSeq})
	}
	return c.withSessionTree(p.Workspace, p.TreeID, false, func(t *turnTree, w sessionWorkspace) error {
		item := session.PendingDelete{TreeID: t.id, WorkspaceID: w.id, HeadSeq: p.BaseHeadSeq}
		if row, err := c.log.Database().GetDeletingTree(c.life, t.id); err == nil {
			return c.resumeDelete(command, t, item, row, nil)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return c.beforeDeleteError(err)
		}
		if err := c.checkIdleRoot(t, w, p.BaseHeadSeq, true); err != nil {
			return err
		}
		return c.deleteArchivedRoot(command, t, w)
	})
}

// Called under the same tree lock as the workspace, idle and head checks.
func (c *Core) deleteArchivedRoot(command context.Context, t *turnTree, w sessionWorkspace) error {
	if t.state.archivedAt == "" {
		return errNotArchived
	}
	ctx, db := c.life, c.log.Database()
	item := session.PendingDelete{TreeID: t.id, WorkspaceID: w.id, HeadSeq: t.state.view.Seq}
	refs, err := c.nativeDeleteRefs(ctx, t.state)
	if err != nil {
		return c.beforeDeleteError(err)
	}
	cleanup, err := db.PrepareCleanup(ctx, item, refs, c.checkDeleteWorkspace)
	if err != nil {
		return c.beforeDeleteError(err)
	}
	marked, err := c.server.InvalidateTree(t.id, func() (bool, error) {
		mark := func() error { return db.MarkTreeDeleting(ctx, item, time.Now(), cleanup) }
		var err error
		if !db.Persistent() && len(refs) > 0 {
			if c.memorySessions == nil {
				return false, errStorage
			}
			err = c.memorySessions.DeleteMemoryNative(ctx, refs, checkNativeWorkspace, mark)
		} else {
			err = mark()
		}
		if err != nil {
			row, readErr := db.GetDeletingTree(c.cutoff, t.id)
			return readErr == nil && row.WorkspaceID == item.WorkspaceID && row.HeadSeq == item.HeadSeq, err
		}
		return true, nil
	})
	if !marked {
		return c.beforeDeleteError(err)
	}
	c.invalidateTree(t)
	if err != nil {
		return errDeleteIncomplete
	}
	row, err := db.GetDeletingTree(ctx, t.id)
	if err != nil {
		return errDeleteIncomplete
	}
	return c.resumeDelete(command, t, item, row, cleanup)
}

// The marked tree is already hidden. Repeat the FULL checkpoint even on a
// retry. No external cleanup may start if the mark is still only in the WAL.
func (c *Core) resumeDelete(command context.Context, t *turnTree, item session.PendingDelete, row session.TreeRow, verifiedCleanup []byte) error {
	if row.WorkspaceID != item.WorkspaceID {
		return errNotFound
	}
	if row.HeadSeq != item.HeadSeq {
		return errHeadConflict
	}
	if t.lease.Load() != nil {
		return errRunBusy
	}
	ctx, db := c.life, c.log.Database()
	if !c.checkDeleteWorkspace(row.Workspace, row.Workspace, row.WorkspaceID) {
		return errDeleteIncomplete
	}
	if err := c.log.CheckpointFull(ctx); err != nil {
		return errDeleteIncomplete
	}
	c.media.ForgetTree(row.WorkspaceKey, t.id)
	if err := db.CleanupCopies(ctx, row, verifiedCleanup, c.checkDeleteWorkspace); err != nil {
		return errDeleteIncomplete
	}
	if db.Persistent() {
		if err := c.pruneCheckpoints(ctx, t.id, true, item.WorkspaceID); err != nil {
			return errDeleteIncomplete
		}
	}
	if err := db.PurgeTreeWithReceipt(ctx, t.id, localipc.CommitReceipt(command, localipc.Empty{})); err != nil {
		return errDeleteIncomplete
	}
	return nil
}

func (c *Core) beforeDeleteError(err error) error {
	if errors.Is(err, session.ErrTreeSeqConflict) {
		return errHeadConflict
	}
	if c.life.Err() != nil {
		return errClosing
	}
	return errStorage
}

func checkNativeWorkspace(created, expected, workspaceID string) bool {
	_, info, id, err := resolveWorkspace(created)
	return err == nil && id == workspaceID && workspaceMatches(expected, info, id)
}

func (c *Core) checkDeleteWorkspace(created, expected, workspaceID string) bool {
	m, err := c.cleanedRootForDelete(expected)
	if err != nil {
		return false
	}
	if m.ID != "" {
		return m.DirectoryID == workspaceID && sameWorktreePath(created, expected)
	}
	return checkNativeWorkspace(created, expected, workspaceID)
}

const (
	archiveRetention time.Duration = 0 // No age authorizes deletion.
	cleanupBatch                   = 32
)

// The worker participates in shutdown, never in the user activity count.
func (c *Core) cleanArchivedSessions() {
	defer c.workers.Done()
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		c.cleanExpiredRoots(time.Now().UTC())
		select {
		case <-c.life.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Core) cleanupWarning(id string) {
	if c.life.Err() == nil {
		c.recordDiagnostic(diagnostics.Warn, diagnostics.TreeCommit, diagnostics.Failed, diagnostics.Fields{TreeID: id})
	}
}

func (c *Core) cleanExpiredRoots(now time.Time) {
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return
	}
	c.maintenance++
	if c.active != 0 {
		// Invalidate a concurrent pairing check without disturbing the
		// normal idle timer, which only runs with zero activity.
		c.idleEpoch++
	}
	c.mu.Unlock()
	defer c.endMaintenance()

	db := c.log.Database()
	if _, err := db.RetireCommands(c.life, c.instance, now); err != nil {
		c.cleanupWarning("")
	}
	pending, err := db.DeletingTrees(c.life, nil, cleanupBatch/2)
	if err != nil {
		c.cleanupWarning("")
	}
	for _, r := range pending {
		if c.life.Err() != nil {
			return
		}
		if err := c.finishPendingDelete(c.life, session.PendingDelete{TreeID: r.TreeID, WorkspaceID: r.WorkspaceID, HeadSeq: r.HeadSeq}); err != nil {
			c.cleanupWarning(r.TreeID)
		}
	}
	// Archives have no expiry. Only finish previously confirmed deletions.
}

func (c *Core) finishPendingDelete(command context.Context, item session.PendingDelete) error {
	t := c.tree(item.TreeID)
	defer c.releaseTree(t)
	if !t.mu.lockUntil(c.life) {
		return errClosing
	}
	defer t.mu.Unlock()
	if t.lease.Load() != nil || !directoryIDPattern.MatchString(item.WorkspaceID) {
		return errStorage
	}
	row, err := c.log.Database().GetDeletingTree(c.life, t.id)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return c.beforeDeleteError(err)
	}
	return c.resumeDelete(command, t, item, row, nil)
}

// Expiry is never authorization to delete an archived tree.
func (c *Core) deleteExpiredRoot(indexedSession, time.Time) error {
	return errHeadConflict
}
