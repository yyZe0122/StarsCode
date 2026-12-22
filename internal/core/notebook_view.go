package core

import (
	"context"
	"errors"
	"math"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// ReadTaskNotebook uses the effective root's projection without recording a
// tool delivery. The client cannot choose another recipient or an older head.
func (c *Core) ReadTaskNotebook(ctx context.Context, p localipc.ReadTaskNotebookParams) (localipc.ReadTaskNotebookResult, error) {
	var zero localipc.ReadTaskNotebookResult
	if !c.beginActivity() {
		return zero, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	w, err := c.historyWorkspace(p.Workspace)
	if err != nil {
		return zero, errInvalidWorkspace
	}
	if !idPattern.MatchString(p.TreeID) {
		return zero, errNotFound
	}
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	if !t.mu.lockUntil(ctx) {
		return zero, context.Cause(ctx)
	}
	defer t.mu.Unlock()
	// Force a catch-up even on a matching cached head. historyState also
	// binds the IPC reply to this tree generation before we read any text.
	s, err := c.historyState(ctx, t, math.MaxInt64, w.matches)
	if err != nil {
		return zero, err
	}
	if s.workflow != nil && !p.AllowWorkflows {
		return zero, localipc.CommandError("unsupported_command")
	}
	if s.view.Seq != p.HeadSeq {
		return zero, errHeadConflict
	}
	policy := c.sharedReadPolicy()
	page, err := c.readNotebook(ctx, s, p.Section, p.Offset)
	if errors.Is(err, driver.InvalidSelection) {
		return zero, errInvalidHistoryCursor
	}
	if err != nil {
		return zero, err
	}
	if !policy.matches(c.sharedReadPolicy()) {
		return zero, errHeadConflict
	}
	out := localipc.TaskNotebookPage{
		Workspace: p.Workspace, TreeID: s.view.TreeID, HeadSeq: s.view.Seq, Section: page.Section, Offset: p.Offset,
		Version: page.Version, NextOffset: page.NextOffset, Items: make([]localipc.TaskNotebookItem, len(page.Items)),
	}
	for j, item := range page.Items {
		out.Items[j] = localipc.TaskNotebookItem{Seq: item.Seq, Kind: item.Kind, Author: item.Author, Text: item.Text, Version: item.Version}
	}
	return localipc.ReadTaskNotebookResult{TaskNotebook: out}, nil
}
