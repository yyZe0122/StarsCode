package core

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func privateContextTool(name string) bool {
	switch name {
	case "recall_context", "mcp__starscode__recall_context", "task_notebook", "mcp__starscode__task_notebook":
		return true
	}
	return false
}

type recallItem struct {
	Ref     string `json:"ref"`
	RunID   string `json:"run_id"`
	Kind    string `json:"kind"`
	Path    string `json:"path,omitempty"`
	Excerpt string `json:"excerpt"`
}

type recallPage struct {
	Items      []recallItem `json:"items"`
	NextOffset int          `json:"next_offset,omitempty"`
}

type recallRead struct {
	body string
	refs []string
	next string
}

func (q sharedScan) readRecall(a driver.RecallArgs, seek string) (recallRead, error) {
	if a.Offset < 0 || a.Path != "" && !validSharedPath(a.Path) ||
		a.Ref == "" && a.RunID == "" && a.Path == "" && strings.TrimSpace(a.Keyword) == "" ||
		a.Ref != "" && (a.Offset != 0 || a.RunID != "" || a.Path != "" || a.Keyword != "") {
		return recallRead{}, driver.InvalidSelection
	}
	matches, err := q.collect(a, seek, maxRecallItems+1)
	if err != nil {
		return recallRead{}, driver.RecallFailed
	}
	items := make([]recallItem, len(matches))
	for i, m := range matches {
		items[i] = recallItem{Ref: m.Ref, RunID: m.RunID, Kind: m.Kind, Path: m.Path,
			Excerpt: sharedHeaderFor(q.lang) + handoffQuote(m.Excerpt)}
	}
	// Account for JSON escaping and the actual continuation field. Move
	// entire excerpts to the next page, never split a receipted part.
	for count := min(len(items), maxRecallItems); ; count-- {
		page := recallPage{Items: items[:count]}
		if count < len(items) {
			page.NextOffset = a.Offset + count
		}
		body, _ := json.Marshal(page)
		if len(body) <= maxRecallBytes {
			read := recallRead{body: string(body), refs: make([]string, count)}
			for i, item := range page.Items {
				read.refs[i] = item.Ref
			}
			if count < len(items) {
				read.next = items[count].Ref
			}
			return read, nil
		}
		if count == 1 {
			return recallRead{}, driver.RecallFailed
		}
	}
}

// Keep one seek hint per invocation. It never stores a query or result body.
// A different filter, visibility policy or random offset counts from scratch.
type recallCursor struct {
	filter string
	offset int
	ref    string
	policy sharedReadPolicy
}

// The tree lock is held when the invocation is assembled. A handoff may
// install the callback now, but it cannot read until its target is effective.
func (c *Core) recallContext(call *scheduledCall) driver.RecallContext {
	r, ref := call.run, call.ref
	t := r.tree
	s := t.state
	binding := s.rootEvidence()
	if pending, ok := s.handoffs[ref.RunID]; ok {
		binding = pending.binding
	}
	current := s.calls[ref.TaskID]
	if !binding.HostTools.RecallRegistered || current.generateImage || ref.TaskID != ref.TreeID {
		return nil
	}
	selected, attempt := current.selection, len(current.rejectedTargets)
	root := recallRecord{RunID: ref.RunID, TaskID: ref.TaskID, StartSeq: ref.Seq, BackendRef: selected.BackendRef}
	var cursor recallCursor // protected by t.mu
	lock := func(ctx context.Context) bool {
		if ctx.Err() != nil || call.ctx.Err() != nil {
			return false
		}
		_, id, err := directoryInfo(r.workspace)
		return err == nil && id == r.workspaceID && t.mu.lockUntil(ctx)
	}
	// Revalidate under the tree lock for each read and each receipt.
	ready := func(ctx context.Context) bool {
		if ctx.Err() != nil || call.ctx.Err() != nil || t.lease.Load() != r || t.problem != nil ||
			call != r.root || call.parent != nil || call.ref != ref || !c.canExecute(call) {
			return false
		}
		s := t.state
		path, err := s.parentPath(ref)
		if err != nil || len(path) != 1 || !s.recallReady(root) || s.selection != selected ||
			len(s.calls[ref.TaskID].rejectedTargets) != attempt || s.workspaceID != r.workspaceID || s.workspace != r.workspace {
			return false
		}
		at, budget := c.sampleBudget(r, s, path)
		deadline, limited := ctx.Deadline()
		return budget.available(at) && (!limited || at.Before(deadline)) && ctx.Err() == nil && c.canExecute(call)
	}
	return func(ctx context.Context, args driver.RecallArgs) (driver.RecallResult, error) {
		var empty driver.RecallResult
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(call.ctx, cancel)
		defer stop()
		filter := bindingHash(args.RunID, args.Path, args.Keyword)
		policy := c.sharedReadPolicy()
		if !lock(ctx) {
			return empty, driver.RecallFailed
		}
		if !ready(ctx) || call.recallQueries >= maxRecallQueries {
			t.mu.Unlock()
			return empty, driver.RecallFailed
		}
		call.recallQueries++
		reader := sharedReader{c, ctx, t.state, selected.Permission, make(map[string]bool), r.promptLanguage}
		q := sharedScan{sharedReader: reader, tree: t, target: selected, lease: r}
		hint := cursor
		t.mu.Unlock()

		var seek string
		if args.Offset > 0 && args.Offset == hint.offset && filter == hint.filter && hint.policy.matches(policy) {
			seek = hint.ref
		}
		read, err := q.readRecall(args, seek)
		if err != nil || !lock(ctx) {
			return empty, driver.RecallFailed
		}
		defer t.mu.Unlock()
		if !policy.matches(c.sharedReadPolicy()) || q.check() != nil || !ready(ctx) {
			return empty, driver.RecallFailed
		}
		page := driver.RecallResult{JSON: read.body}
		if len(read.refs) == 0 {
			return page, nil
		}
		row := root
		row.Refs = read.refs
		if c.commitRunning(call, contextRecall, row) != nil || ctx.Err() != nil || call.ctx.Err() != nil {
			return empty, driver.RecallFailed
		}
		seq := t.state.view.Seq
		deadline, limited := ctx.Deadline()
		if limited && !time.Now().Before(deadline) {
			return empty, driver.RecallFailed
		}
		if read.next != "" {
			cursor = recallCursor{filter, args.Offset + len(read.refs), read.next, policy}
		}
		// The driver's short-lived tool context ends on return. The original
		// deadline and the scheduled root still constrain later acknowledgments.
		page.Received = func() error {
			var live context.Context = call.ctx
			if limited {
				var cancel context.CancelFunc
				live, cancel = context.WithDeadline(live, deadline)
				defer cancel()
			}
			if !lock(live) {
				return driver.RecallFailed
			}
			defer t.mu.Unlock()
			if !ready(live) || !t.state.canReceive(seq) || c.commitRunning(call, contextReceived, receivedRecord{seq}) != nil {
				return driver.RecallFailed
			}
			return nil
		}
		return page, nil
	}
}
