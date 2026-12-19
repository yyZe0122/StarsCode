package core

import (
	"cmp"
	"context"

	"encoding/json"
	"path/filepath"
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

	limit = cmp.Or(limit, localipc.WorkspaceIndexLimit)
	heads := make([]executionHead, 0, limit+1)
	for len(heads) <= limit {
		var page []session.TreeRow
		if workspace == nil {
			page, err = c.log.Database().ListAllTrees(ctx, after, limit+1)
		} else {
			page, err = c.log.Database().ListTrees(ctx, workspaceKey(target.id), false, after, limit+1)
		}
		if err := c.indexPageError(ctx, err); err != nil {
			return "", false, err
		}
		for _, row := range page {
			after = row.TreeID
			if workspace != nil {
				var index treeIndex
				if json.Unmarshal(row.Summary, &index) != nil {
					partial = true
					continue
				}
				if !index.Workflow || !target.matches(row.Workspace, row.WorkspaceID) {
					continue
				}
			}
			at, parseErr := time.Parse(time.RFC3339Nano, row.UpdatedAt)
			if parseErr != nil {
				partial = true
				continue
			}
			heads = append(heads, executionHead{session.TreeSummary{TreeID: row.TreeID, UpdatedAt: at}, row.HeadSeq})
			if len(heads) > limit {
				break
			}
		}
		if len(page) <= limit {
			break
		}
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
