package core

import (
	"context"
	"errors"
	"os"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

const (
	errHeadConflict    = localipc.CommandError("head_conflict")
	errInvalidTitle    = localipc.CommandError("invalid_title")
	errSessionArchived = localipc.CommandError("session_archived")
	errNotArchived     = localipc.CommandError("not_archived")
	manualLostRun      = "manual_lost_run"
)

// RenameRoot runs under the Core lifetime once IPC has accepted the write.
func (c *Core) RenameRoot(command context.Context, p localipc.RenameRootParams) error {
	return c.withSessionTree(p.Workspace, p.TreeID, false, func(t *turnTree, w sessionWorkspace) error {
		if err := c.checkIdleRoot(t, w, p.BaseHeadSeq, false); err != nil {
			return err
		}
		if !localipc.ValidSessionTitle(p.Title) || c.shouldWithholdInput(p.Title) {
			return errInvalidTitle
		}
		return c.commitSession(command, t, rootRenamed, renameRecord{Title: p.Title})
	})
}

// The event envelope supplies both values. The stored payload is always {}.
type rootStateRecord struct {
	kind string
	at   string
}

func (s *treeState) workflowBusy() bool {
	w := s.workflow
	return w != nil && (w.NeedsDecision != nil || !w.Completed && !w.Terminated)
}

func (s *treeState) checkRootState(kind string) error {
	if s.active != "" || s.lastRun == "" || (s.archivedAt != "") != (kind == rootUnarchived) {
		return errors.New("invalid root state transition")
	}
	switch kind {
	case rootArchived:
		if !s.workflowBusy() {
			return nil
		}
	case rootUnarchived:
		return nil
	case rootPinned, rootUnpinned:
		if (s.pinnedAt != "") == (kind == rootUnpinned) {
			return nil
		}
	}
	return errors.New("invalid root state change")
}

func (c *Core) commitSession(command context.Context, t *turnTree, kind string, record any) error {
	err := c.commit(localipc.WithCommand(c.life, command), t, kind, record)
	if err == context.Canceled {
		return errClosing
	}
	return err
}

func (c *Core) SetRootArchived(command context.Context, p localipc.SetRootArchivedParams) error {
	return c.withSessionTree(p.Workspace, p.TreeID, false, func(t *turnTree, w sessionWorkspace) error {
		if err := c.checkIdleRoot(t, w, p.BaseHeadSeq, true); err != nil {
			return err
		}
		if t.state.workflowBusy() {
			return errRunBusy
		}
		if (t.state.archivedAt != "") == p.Archived {
			return nil
		}
		kind := rootUnarchived
		if p.Archived {
			kind = rootArchived
		}
		return c.commitSession(command, t, kind, rootStateRecord{kind: kind})
	})
}

func (c *Core) SetRootPinned(command context.Context, p localipc.SetRootPinnedParams) error {
	return c.withSessionTree(p.Workspace, p.TreeID, false, func(t *turnTree, w sessionWorkspace) error {
		if err := c.checkIdleRoot(t, w, p.BaseHeadSeq, false); err != nil {
			return err
		}
		if (t.state.pinnedAt != "") == p.Pinned {
			return nil
		}
		kind := rootUnpinned
		if p.Pinned {
			kind = rootPinned
		}
		return c.commitSession(command, t, kind, rootStateRecord{kind: kind})
	})
}

func (c *Core) ResolveRootRun(command context.Context, p localipc.ResolveRootRunParams) error {
	return c.withSessionTree(p.Workspace, p.TreeID, true, func(t *turnTree, w sessionWorkspace) error {
		if !p.Confirmed || p.State != failed && p.State != cancelled {
			return localipc.CommandError("protocol_error")
		}
		err := c.checkSessionHead(t, w, func(s *treeState) error {
			if s.workflow != nil {
				return errNotFound
			}
			if s.archivedAt != "" {
				return errSessionArchived
			}
			if s.view.Seq != p.BaseHeadSeq || s.active == "" || s.instance == "" || s.instance == c.instance {
				return errHeadConflict
			}
			return nil
		})
		if err != nil {
			return err
		}
		return c.commitSession(command, t, runFinished, finishRecord{RunID: t.state.active, State: p.State, RunResolution: manualLostRun})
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
func (c *Core) withSessionTree(workspace, treeID string, ordinaryOnly bool, change func(*turnTree, sessionWorkspace) error) error {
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
			if ordinaryOnly && r.isWorkflow || !w.matches(r.workspace, r.workspaceID) {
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

// Interactive changes always pass a live sessionWorkspace. Expiry alone
// can pass a historyWorkspace after verifying the cleanup receipt.
type sessionHeadWorkspace interface {
	matches(path, id string) bool
}

// The caller holds t.mu through the change. Keep the live-root check separate
// so a removed tree's pending cleanup can be examined under the same lock.
func (c *Core) checkIdleRoot(t *turnTree, w sessionHeadWorkspace, base int64, allowArchived bool) error {
	return c.checkSessionHead(t, w, func(s *treeState) error {
		if !allowArchived && s.archivedAt != "" {
			return errSessionArchived
		}
		if s.active != "" {
			return errRunUnresolved
		}
		if s.view.Seq != base {
			return errHeadConflict
		}
		return nil
	})
}

func (c *Core) checkSessionHead(t *turnTree, w sessionHeadWorkspace, check func(*treeState) error) error {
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
	_, err := c.syncTreeChecked(c.life, t, w.matches, check)
	if c.life.Err() != nil {
		return errClosing
	}
	if errors.Is(err, errUnsupportedTree) {
		return errNotFound
	}
	return err
}
