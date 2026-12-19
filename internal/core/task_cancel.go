package core

import (
	"context"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// CancelTask accepts a cancellation only while this exact child invocation is open.
func (c *Core) CancelTask(p localipc.CancelTaskParams) error {
	if !idPattern.MatchString(p.TreeID) || !idPattern.MatchString(p.RunID) ||
		!idPattern.MatchString(p.TaskID) || p.AdmissionSeq <= 0 {
		return errNotFound
	}
	if !c.beginActivity() {
		return errClosing
	}
	defer c.endActivity()

	// The lease's workspace identity is immutable. Pin the tree across the
	// directory checks and recheck the lease under the scheduler lock.
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	r := t.lease.Load()
	_, info, id, err := resolveWorkspace(p.Workspace)
	if err != nil {
		return errInvalidWorkspace
	}
	if r == nil {
		if !t.mu.lockUntil(c.life) {
			return errClosing
		}
		defer t.mu.Unlock()
		if t.lease.Load() != nil {
			return errNotFound
		}
		return c.checkSessionHead(t, sessionWorkspace{info, id}, func(s *treeState) error {
			if s.archivedAt != "" {
				return errSessionArchived
			}
			return errNotFound
		})
	}
	if r.workspaceID != id || !workspaceMatches(r.workspace, info, id) {
		return errNotFound
	}

	ref := driver.ParentRef{TreeID: p.TreeID, RunID: p.RunID, TaskID: p.TaskID, Seq: p.AdmissionSeq}
	c.mu.Lock()
	defer c.mu.Unlock()
	if t.lease.Load() != r || r.id != p.RunID {
		return errNotFound
	}
	call := r.calls[p.TaskID]
	if call == nil || call.parent == nil || call.ref != ref {
		return errNotFound
	}
	now := time.Now()
	if !c.allowedAtLocked(call, now) {
		return errNotFound
	}
	c.cancelCallLocked(call, cancelSubtree, driver.Cancellation{At: now, Cause: context.Canceled})
	c.grantSlotsLocked()
	return nil
}
