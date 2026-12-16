package core

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

type executionHead struct {
	session.TreeSummary
	seq int64
}

// Replay only this committed prefix into a detached projection. Observers see
// validated records before apply, including the previous call for usage totals.
func (c *Core) replayExecution(ctx context.Context, h executionHead, observe func(*treeState, session.TreeEvent, any) error) (*treeState, error) {
	s := emptyTree(h.TreeID)
	err := c.log.WalkTreePrefix(ctx, h.TreeID, h.seq, func(event session.TreeEvent) error {
		record, err := decodeVersionedTreeRecord(event, s.interactionVersion)
		if err != nil {
			return err
		}
		if event.Seq == 1 {
			start, ok := record.(startRecord)
			if !ok || !filepath.IsAbs(start.Workspace) || !directoryIDPattern.MatchString(start.WorkspaceID) {
				return errStorage
			}
		}
		view, err := s.project(event.Seq, record, c.history)
		if err != nil {
			return err
		}
		if err := observe(s, event, record); err != nil {
			return err
		}
		s.apply(view, record, c.history)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// A nil workspace selects profile usage across all recorded workspaces,
// including moved or deleted directories. A workflow list always resolves
// the requested directory and verifies the tree's recorded identity.
func (c *Core) scanExecutions(ctx context.Context, workspace *string, after string, limit int,
	accept func(*treeState, time.Time, usageTotals) bool) (next string, partial bool, err error) {
	if limit < 0 || limit > localipc.WorkspaceIndexLimit || after != "" && !idPattern.MatchString(after) {
		return "", false, localipc.CommandError("protocol_error")
	}
	if !c.beginActivity() {
		return "", false, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	var target sessionWorkspace
	if workspace != nil {
		_, info, id, err := resolveWorkspace(*workspace)
		if err != nil {
			return "", false, errInvalidWorkspace
		}
		target = sessionWorkspace{info, id}
	}

	// Directory order is unspecified. Retain at most one page plus a lookahead.
	limit = cmp.Or(limit, localipc.WorkspaceIndexLimit)
	heads := make([]executionHead, 0, limit+1)
	partial, err = c.log.ScanExecutionHeads(ctx, func(id string, first session.TreeEvent) (bool, error) {
		if id <= after || len(heads) > limit && id >= heads[limit].TreeID {
			return false, nil
		}
		if first.Type != runStarted {
			return false, errStorage
		}
		if workspace == nil {
			return true, nil
		}
		row, err := decodeTreeRecord(first)
		if err != nil {
			return false, err
		}
		start := row.(startRecord)
		if !start.validIdentity() || !filepath.IsAbs(start.Workspace) || !directoryIDPattern.MatchString(start.WorkspaceID) {
			return false, errStorage
		}
		return start.WorkflowVersion != 0 && target.matches(start.Workspace, start.WorkspaceID), nil
	}, func(summary session.TreeSummary, seq int64) {
		i, found := slices.BinarySearchFunc(heads, summary.TreeID, func(h executionHead, id string) int {
			return cmp.Compare(h.TreeID, id)
		})
		if found {
			return
		}
		if len(heads) > limit {
			heads = heads[:limit]
		}
		heads = slices.Insert(heads, i, executionHead{summary, seq})
	})
	// ScanExecutionHeads reports an all-corrupt selection as an error. These
	// indexes can still return an empty page marked partial.
	if errors.Is(err, session.ErrTreeCorrupt) {
		partial, err = true, nil
	}
	if err := c.indexPageError(ctx, err); err != nil {
		return "", false, err
	}

	var last string
	for i, h := range heads {
		if i == limit {
			next = last
			break
		}
		var usage treeUsage
		if workspace == nil {
			usage = newTreeUsage()
		}
		s, err := c.replayExecution(ctx, h, func(s *treeState, event session.TreeEvent, record any) error {
			if workspace == nil {
				return usage.observe(s, record)
			}
			if event.Seq == 1 {
				start := record.(startRecord)
				if start.WorkflowVersion == 0 || !target.matches(start.Workspace, start.WorkspaceID) {
					return errStorage
				}
			}
			return nil
		})
		if err != nil {
			if cause := c.indexPageError(ctx, nil); cause != nil {
				return "", false, cause
			}
			partial = true
		} else if !accept(s, h.UpdatedAt, usage.totals) {
			next = last
			break
		}
		last = h.TreeID
	}
	return next, partial, c.indexPageError(ctx, nil)
}

func (c *Core) ListWorkflowRuns(ctx context.Context, p localipc.ListWorkflowRunsParams) (localipc.WorkflowRunsPage, error) {
	page := localipc.WorkflowRunsPage{Runs: []localipc.WorkflowRun{}}
	var err error
	page.NextAfterID, page.Partial, err = c.scanExecutions(ctx, &p.Workspace, p.AfterID, p.Limit, func(s *treeState, at time.Time, _ usageTotals) bool {
		// Only consult the live lease. Do not load or seed a live tree.
		t := c.tree(s.view.TreeID)
		v := c.workflowSnapshot(t, s)
		c.releaseTree(t)
		_, state, pending := v.status()
		run := localipc.WorkflowRun{
			TreeID: s.view.TreeID, HeadSeq: s.view.Seq, StateSeq: v.StateSeq, UpdatedAt: at.Format(time.RFC3339Nano),
			WorkflowRef: s.workflowRef, LastRunID: s.lastRun, State: state, Pending: pending,
			InteractionPending: s.active != "" && pending == nil && len(s.view.Pending) > 0,
		}
		if s.active != "" {
			id := cmp.Or(v.InFlight, v.Graph.StarID())
			n := v.Nodes[id]
			run.Current = &localipc.WorkflowCurrent{
				NodeID: id, Status: n.Status, AttemptNo: n.AttemptNo,
				TaskID: n.TaskID, RunID: n.RunID, AdmissionSeq: n.AdmissionSeq,
			}
		}
		page.Runs = append(page.Runs, run)
		return true
	})
	if err != nil {
		return localipc.WorkflowRunsPage{}, err
	}
	// All variable fields are bounded IDs, enums and a fixed action set.
	return page, nil
}
