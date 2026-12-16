package core

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func recallTool(name string) bool {
	return name == "recall_context" || name == "mcp__starscode__recall_context"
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

// The committed sources are already ordered by event sequence. Count only
// visible matches, reading one extra match to decide whether a cursor exists.
func (r sharedReader) recallPage(a driver.RecallArgs) (string, []string, error) {
	if a.Offset < 0 || a.Path != "" && !validSharedPath(a.Path) ||
		a.Ref == "" && a.RunID == "" && a.Path == "" && strings.TrimSpace(a.Keyword) == "" ||
		a.Ref != "" && (a.Offset != 0 || a.RunID != "" || a.Path != "" || a.Keyword != "") {
		return "", nil, driver.InvalidSelection
	}
	s := r.s
	order := s.shared.order
	if a.Ref != "" {
		src, part, ok := s.shared.resolve(a.Ref)
		if !ok || s.sharedState(src, part, s.selection) == "excluded" {
			return `{"items":[]}`, nil, nil
		}
		order = []int64{src.seq}
	}
	items := make([]recallItem, 0, maxRecallItems+1)
	skip, keyword := a.Offset, strings.ToLower(a.Keyword)
sources:
	for _, id := range order {
		if r.ctx.Err() != nil {
			return "", nil, driver.RecallFailed
		}
		src := s.shared.sources[id]
		if src.withdrawn || src.excluded || src.run == s.active || s.runEnds[src.run] == 0 ||
			src.requires&^r.permission != 0 || a.RunID != "" && src.run != a.RunID {
			continue
		}
		text, path, err := r.read(src)
		if err != nil {
			return "", nil, driver.RecallFailed
		}
		if text == "" {
			continue
		}
		for i, part := range sharedParts(text) {
			n := int64(i + 1)
			if s.sharedState(src, n, s.selection) == "excluded" || a.Ref != "" && src.reference(n) != a.Ref ||
				a.Path != "" && path != a.Path || keyword != "" && !strings.Contains(strings.ToLower(part), keyword) {
				continue
			}
			if skip > 0 {
				skip--
				continue
			}
			items = append(items, recallItem{Ref: src.reference(n), RunID: src.run, Kind: src.kind, Path: path,
				Excerpt: sharedHeaderFor(r.lang) + handoffQuote(part)})
			if len(items) > maxRecallItems {
				break sources
			}
		}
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
			refs := make([]string, count)
			for i, item := range page.Items {
				refs[i] = item.Ref
			}
			return string(body), refs, nil
		}
		if count == 1 {
			return "", nil, driver.RecallFailed
		}
	}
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
		_, id, err := directoryInfo(r.workspace)
		if err != nil || id != r.workspaceID {
			return false
		}
		at, budget := c.sampleBudget(r, s, path)
		deadline, limited := ctx.Deadline()
		return budget.available(at) && (!limited || at.Before(deadline)) && ctx.Err() == nil && c.canExecute(call)
	}
	return func(ctx context.Context, args driver.RecallArgs) (driver.RecallResult, error) {
		var empty driver.RecallResult
		if !t.mu.lockUntil(ctx) {
			return empty, driver.RecallFailed
		}
		defer t.mu.Unlock()
		if !ready(ctx) || call.recallQueries >= maxRecallQueries {
			return empty, driver.RecallFailed
		}
		call.recallQueries++
		reader := sharedReader{c, ctx, t.state, selected.Permission, make(map[string]bool), r.promptLanguage}
		body, refs, err := reader.recallPage(args)
		if err != nil || !ready(ctx) {
			return empty, driver.RecallFailed
		}
		page := driver.RecallResult{JSON: body}
		if len(refs) == 0 {
			return page, nil
		}
		row := root
		row.Refs = refs
		if c.commitRunning(call, contextRecall, row) != nil || ctx.Err() != nil || call.ctx.Err() != nil {
			return empty, driver.RecallFailed
		}
		seq := t.state.view.Seq
		deadline, limited := ctx.Deadline()
		if limited && !time.Now().Before(deadline) {
			return empty, driver.RecallFailed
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
			if !t.mu.lockUntil(live) {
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
