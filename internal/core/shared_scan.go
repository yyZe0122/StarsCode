package core

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// An offset counts only visible matches. A saved credential or a change
// in the set of live configurations can change even the skipped prefix.
// Use the same saved-config generation and snapshot set as the input filter.
type sharedReadPolicy struct {
	generation uint64
	live       map[*providerconfig.Snapshot]bool
}

func (c *Core) sharedReadPolicy() sharedReadPolicy {
	c.configMu.Lock()
	defer c.configMu.Unlock()
	live := make(map[*providerconfig.Snapshot]bool, len(c.inUse)+1)
	for snapshot := range c.inUse {
		live[snapshot] = true
	}
	if c.snapshot != nil {
		live[c.snapshot] = true
	}
	return sharedReadPolicy{c.quotaGeneration, live}
}

func (p sharedReadPolicy) matches(current sharedReadPolicy) bool {
	return p.generation == current.generation && maps.Equal(p.live, current.live)
}

// Management reads pin a head. A live recall pins the active root instead:
// output and receipts can advance the head, but completed sources cannot be
// edited during that run. Access mutable projection data only under tree.mu.
type sharedScan struct {
	sharedReader
	tree   *turnTree
	target driver.Selection
	head   int64
	lease  *turn
}

func (q sharedScan) check() error {
	if err := context.Cause(q.ctx); err != nil {
		return err
	}
	if q.tree.problem != nil {
		return q.tree.problem
	}
	if q.tree.state != q.s || q.head != 0 && q.s.view.Seq != q.head {
		return errHeadConflict
	}
	if q.lease != nil && (q.tree.lease.Load() != q.lease || q.s.active != q.lease.id || q.s.selection != q.target) {
		return driver.RecallFailed
	}
	return nil
}

// The order is append-only. Bound it to the completed prefix and, if
// requested, to this run's admission and finish. Exact refs need no search.
func (q sharedScan) sourceRange(a driver.RecallArgs, seek string) ([]int64, int64, error) {
	if !q.tree.mu.lockUntil(q.ctx) {
		return nil, 0, context.Cause(q.ctx)
	}
	defer q.tree.mu.Unlock()
	if err := q.check(); err != nil {
		return nil, 0, err
	}
	s := q.s
	if a.Ref != "" {
		src, part, ok := s.shared.resolve(a.Ref)
		if !ok || s.sharedState(src, part, q.target) == "excluded" {
			return nil, 0, nil
		}
		return []int64{src.seq}, part, nil
	}
	order := s.shared.order
	if a.RunID != "" {
		end := s.runEnds[a.RunID]
		start := s.shared.runs[a.RunID].admission
		if start == 0 || end == 0 {
			order = nil
		} else {
			lo, _ := slices.BinarySearch(order, start)
			hi, found := slices.BinarySearch(order, end)
			if found {
				hi++
			}
			order = order[lo:hi]
		}
	} else if s.active != "" {
		end, _ := slices.BinarySearch(order, s.calls[s.view.TreeID].seq)
		order = order[:end]
	}
	if seek == "" {
		return order, 1, nil
	}
	src, part, ok := s.shared.resolve(seek)
	i, found := slices.BinarySearch(order, src.seq)
	if !ok || !found {
		return nil, 0, errInvalidHistoryCursor
	}
	return order[i:], part, nil
}

type sharedCandidateView struct {
	sharedSourceView
	states []string
}

func (q sharedScan) batch(ids []int64, pathOnly, markers bool) ([]sharedCandidateView, error) {
	if !q.tree.mu.lockUntil(q.ctx) {
		return nil, context.Cause(q.ctx)
	}
	defer q.tree.mu.Unlock()
	if err := q.check(); err != nil {
		return nil, err
	}
	target := q.target
	if q.head == 0 {
		// Prior receipts do not hide a recall result. Only exclusions matter.
		target.BackendRef = ""
	}
	batch := make([]sharedCandidateView, 0, len(ids))
	for _, id := range ids {
		src := q.s.shared.sources[id]
		if !q.readable(src) || !markers && src.excluded ||
			pathOnly && (src.kind != "tool" || src.corrected || src.ref == (session.TreeInputRef{})) {
			continue
		}
		states := make([]string, src.partCount())
		visible := markers
		for i := range states {
			states[i] = q.s.sharedState(src, int64(i+1), target)
			visible = visible || states[i] != "excluded"
		}
		if visible {
			batch = append(batch, sharedCandidateView{q.s.sharedView(src), states})
		}
	}
	return batch, nil
}

// A management cursor identifies the last returned fragment. A recall hint
// identifies the first unreturned match, including after JSON byte trimming.
// Validate the anchor itself under the same full filter as any other match.
func (q sharedScan) collect(a driver.RecallArgs, seek string, limit int) ([]localipc.SharedContextItem, error) {
	order, first, err := q.sourceRange(a, seek)
	if err != nil {
		return nil, err
	}
	items := make([]localipc.SharedContextItem, 0, limit)
	keyword, skip := strings.ToLower(a.Keyword), a.Offset
	markers := q.head != 0 && keyword == "" && a.Path == ""
	if seek != "" {
		skip = 0
	}
	var run string
	for len(order) != 0 {
		n := min(len(order), limit)
		batch, err := q.batch(order[:n], a.Path != "", markers)
		if err != nil {
			return nil, err
		}
		order = order[n:]
		for _, v := range batch {
			if err := context.Cause(q.ctx); err != nil {
				return nil, err
			}
			src := v.src
			if run != src.run {
				clear(q.restricted)
				run = src.run
			}
			text, path, err := q.readView(v.sharedSourceView)
			if err != nil {
				return nil, err
			}
			if text == "" || a.Path != "" && path != a.Path {
				continue
			}
			// A typical reply depends only on the input just checked. A
			// correction must never stand in for the original dependency.
			if !v.run.restricted && len(v.run.inputs) == 1 && v.run.inputs[0] == src.ref {
				q.restricted[src.run] = false
			}
			parts := sharedParts(text)
			if len(parts) != len(v.states) {
				return nil, errStorage
			}
			for i := int(first) - 1; i < len(parts); i++ {
				part, state := parts[i], v.states[i]
				if !markers && state == "excluded" || keyword != "" && !strings.Contains(strings.ToLower(part), keyword) {
					continue
				}
				ref := src.reference(int64(i + 1))
				if seek != "" {
					if ref != seek {
						return nil, errInvalidHistoryCursor
					}
					seek = ""
					if q.head != 0 {
						continue
					}
				}
				if skip > 0 {
					skip--
					continue
				}
				item := localipc.SharedContextItem{Ref: ref, RunID: src.run, TaskID: src.task, AdmissionSeq: src.admission, Kind: src.kind, State: state}
				if state != "excluded" {
					item.Pinned, item.Confirmed, item.Path, item.Excerpt = src.pinned, src.confirmed, path, part
				}
				items = append(items, item)
				if a.Ref != "" || len(items) == limit {
					return items, nil
				}
			}
			first = 1
		}
	}
	if seek != "" {
		return nil, errInvalidHistoryCursor
	}
	return items, nil
}
