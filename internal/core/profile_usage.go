package core

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type usageTotals map[localipc.ProfileUsageKey]localipc.ProfileUsageSummary

type treeUsage struct {
	totals   usageTotals
	reported map[string]int64 // task ID -> last reported admission sequence within this tree
}

func newTreeUsage() treeUsage {
	return treeUsage{make(usageTotals), make(map[string]int64)}
}

// Observe a validated transition before apply. The projection pins each call
// to its run, task and admission sequence. Only a fresh admission resets
// started, never a candidate switch or a return from waiting for a slot.
func (u treeUsage) observe(s *treeState, record any) error {
	id := s.view.TreeID
	var delta *providerapi.Usage
	var start bool
	switch row := record.(type) {
	case taskStateRecord:
		start = row.TaskID == id && row.State == running
	case modelMeasureRecord:
		// Match the same task as its normal usage event. Handoff and
		// workflow follow-ups have their own accounting outside the role.
		if id, _ = s.nativeMeasureTask(row.CallSeq); id != "" {
			delta = (*providerapi.Usage)(&row.Usage)
		}
	case outputRecord:
		id = s.outputTaskID(row.Event)
		switch row.Event.Type {
		case "task_start":
			start = id != s.view.TreeID
		case "usage":
			delta = row.Event.Usage
		case "task_end":
			if row.BackendInterrupted {
				delta = row.Event.Usage
			}
		}
	case finishRecord:
		if row.BackendInterrupted {
			delta = row.Usage
		}
	}
	if !start && delta == nil {
		return nil
	}
	call := s.calls[id]
	if start && call.started || delta != nil && !call.started {
		return nil
	}
	profile := s.nodes[id].profile
	if id == s.view.TreeID {
		profile = s.rootProfile
	}
	if profile.Ref == (driver.ProfileRef{}) {
		return nil
	}
	key := localipc.ProfileUsageKey{Kind: profile.Kind, Scope: profile.Ref.Scope, ProfileID: profile.Ref.ProfileID}
	if key.Scope != driver.GlobalScope {
		key.WorkspaceKey = workspaceKey(s.workspaceID)
	}
	row := u.totals[key]
	if start {
		row.ProfileUsageKey = key
		row.Calls++
	} else {
		// Drivers already subtract any resumed thread baseline. A reported
		// total includes cached tokens. Fall back to disjoint components
		// only when the provider omitted the total.
		if _, ok := addBackendUsage(providerapi.Usage{}, delta); !ok {
			return errStorage
		}
		tokens := delta.TotalTokens
		if !delta.Has(providerapi.UsageTotal) {
			if delta.PromptTokens() > math.MaxInt64-delta.OutputTokens {
				return errStorage
			}
			tokens = delta.PromptTokens() + delta.OutputTokens
		}
		// The profile index counts positive token contributions only.
		// Zero readings and cost-only receipts remain in the tree.
		if tokens == 0 {
			return nil
		}
		if row.TotalTokens > math.MaxInt64-int64(tokens) {
			return errStorage
		}
		row.TotalTokens += int64(tokens)
		if u.reported[id] != call.seq {
			u.reported[id] = call.seq
			row.ReportedCalls++
		}
	}
	u.totals[key] = row
	return nil
}

// Account for complete encoded rows, including escaped IDs and growing
// counters. Only commit a whole tree so the exclusive cursor stays valid.
func (totals usageTotals) merge(tree usageTotals, used *int) bool {
	size := *used
	for key, row := range tree {
		previous, ok := totals[key]
		if previous.TotalTokens > math.MaxInt64-row.TotalTokens || previous.Calls > math.MaxInt64-row.Calls {
			return false
		}
		if ok {
			before, _ := json.Marshal(previous)
			size -= len(before) + 1
		}
		row.Calls += previous.Calls
		row.ReportedCalls += previous.ReportedCalls
		row.TotalTokens += previous.TotalTokens
		after, _ := json.Marshal(row)
		size += len(after) + 1
		if size > localipc.MaxPayloadBytes {
			return false
		}
		tree[key] = row
	}
	maps.Copy(totals, tree)
	*used = size
	return true
}

func (c *Core) ProfileUsage(ctx context.Context, p localipc.ProfileUsageParams) (localipc.UsagePage, error) {
	totals := make(usageTotals)
	used := 512 // frame header, envelope, longest request ID and tree cursor
	next, partial, err := c.scanExecutions(ctx, nil, p.AfterID, p.Limit, func(_ *treeState, _ time.Time, tree usageTotals) bool {
		return totals.merge(tree, &used)
	})
	if err != nil {
		return localipc.UsagePage{}, err
	}
	rows := slices.SortedFunc(maps.Values(totals), func(a, b localipc.ProfileUsageSummary) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Scope, b.Scope),
			cmp.Compare(a.ProfileID, b.ProfileID), cmp.Compare(a.WorkspaceKey, b.WorkspaceKey))
	})
	if rows == nil {
		rows = []localipc.ProfileUsageSummary{}
	}
	return localipc.UsagePage{Usage: rows, Partial: partial, NextAfterID: next}, nil
}
