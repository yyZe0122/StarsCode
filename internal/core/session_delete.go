package core

import (
	"context"
	"errors"
	"os"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const errDeleteIncomplete = localipc.CommandError("delete_incomplete")

// DeleteRoot owns the write after acceptance, including cleanup after disconnect.
func (c *Core) DeleteRoot(_ context.Context, p localipc.DeleteRootParams) error {
	return c.withSessionTree(p.Workspace, p.TreeID, func(t *turnTree, w sessionWorkspace) error {
		ctx, base := c.life, p.BaseHeadSeq
		persistent := c.log.Persistent()
		finish := func() (bool, error) {
			return c.log.FinishTreeDelete(ctx, w.id, t.id, base, checkNativeWorkspace)
		}
		if persistent {
			// A matching manifest already passed the live tree's checks.
			matched, err := finish()
			if matched {
				if err != nil {
					return errDeleteIncomplete
				}
				return nil
			}
			if err != nil {
				return c.beforeDeleteError(err)
			}
		}
		if err := c.checkIdleRoot(t, w, base); err != nil {
			return err
		}
		refs, err := c.nativeDeleteRefs(ctx, t.state)
		if err != nil {
			return c.beforeDeleteError(err)
		}
		moved, err := c.server.InvalidateTree(t.id, func() (bool, error) {
			if persistent {
				return c.log.StageTreeDelete(ctx, w.id, t.id, base, refs, checkNativeWorkspace)
			}
			remove := func() error { return c.log.DeleteMemoryTree(ctx, t.id, base) }
			if len(refs) == 0 {
				err := remove()
				return err == nil, err
			}
			engine := c.memoryDeleteEngine(w)
			if engine == nil {
				return false, errStorage
			}
			err := engine.DeleteMemoryNative(ctx, refs, checkNativeWorkspace, remove)
			return err == nil, err
		})
		if !moved {
			return c.beforeDeleteError(err)
		}
		// The move wins even if the following directory sync failed.
		c.media.ForgetTree(workspaceKey(w.id), t.id)
		c.invalidateTree(t)
		if err != nil {
			return errDeleteIncomplete
		}
		if persistent {
			if matched, err := finish(); !matched || err != nil {
				return errDeleteIncomplete
			}
		}
		return nil
	})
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

type memoryNativeDeleter interface {
	DeleteMemoryNative(context.Context, []session.NativeDeleteRef, session.NativeWorkspaceCheck, func() error) error
}

// Each ephemeral Engine owns a separate Store. Opening another Engine cannot
// recover the original sessions.
func (c *Core) memoryDeleteEngine(w sessionWorkspace) memoryNativeDeleter {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, entry := range c.workspaces {
		if !entry.stale && entry.id == w.id && os.SameFile(entry.info, w.info) {
			engine, _ := entry.engine.(memoryNativeDeleter)
			return engine
		}
	}
	return nil
}
