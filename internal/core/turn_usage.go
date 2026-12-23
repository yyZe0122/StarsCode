package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// TurnUsage reads only the requested run's confirmed prefix. The tree stays
// pinned for deletion checks, but appends can proceed during paging and packing.
func (c *Core) TurnUsage(ctx context.Context, p localipc.TurnUsageParams) (localipc.TurnUsageResult, error) {
	var zero localipc.TurnUsageResult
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
	tree := c.tree(p.TreeID)
	defer c.releaseTree(tree)
	start, last, err := c.turnUsageBounds(ctx, tree, p, w.matches)
	var result localipc.TurnUsageResult
	if err == nil {
		result, err = c.readTurnUsage(ctx, p, start, last)
		if check := tree.checkHistoryRead(ctx); check != nil {
			return zero, check
		}
		if err != nil && !errors.Is(err, errInvalidHistoryCursor) {
			err = errStorage
		}
	}
	if c.life.Err() != nil {
		return zero, errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return zero, cause
	}
	if errors.Is(err, errStorage) {
		return zero, errStorage
	}
	return result, err
}

func (c *Core) turnUsageBounds(ctx context.Context, tree *turnTree, p localipc.TurnUsageParams, match func(string, string) bool) (int64, int64, error) {
	if !tree.mu.lockUntil(ctx) {
		return 0, 0, context.Cause(ctx)
	}
	defer tree.mu.Unlock()
	s, err := c.historyState(ctx, tree, p.HeadSeq, match)
	if err != nil {
		return 0, 0, err
	}
	if p.HeadSeq < 1 || p.HeadSeq > s.view.Seq || p.Offset < 0 {
		return 0, 0, errInvalidHistoryCursor
	}
	run, err := s.visibleRun(ctx, c.log.Database(), p.RunID, p.HeadSeq)
	if err != nil {
		return 0, 0, err
	}
	starts := s.ruleStarts[p.RunID]
	if len(starts) == 0 || starts[0].seq != run.StartSeq || s.runEnds[p.RunID] != run.EndSeq {
		return 0, 0, errStorage
	}
	last := p.HeadSeq
	if run.EndSeq != 0 {
		last = min(last, run.EndSeq)
	}
	return run.StartSeq, last, nil
}

func (c *Core) readTurnUsage(ctx context.Context, p localipc.TurnUsageParams, start, last int64) (localipc.TurnUsageResult, error) {
	var zero localipc.TurnUsageResult
	b := newTurnMeter(p, start)
	for after := start - 1; after < last; {
		events, err := c.historyRows(ctx, p.TreeID, p.HeadSeq, after+1, last, false)
		if err != nil || len(events) == 0 {
			return zero, errStorage
		}
		for _, e := range events {
			if err := context.Cause(ctx); err != nil {
				return zero, err
			}
			if e.Seq != after+1 || e.Seq > last {
				return zero, errStorage
			}
			after = e.Seq
			switch e.Type {
			case runStarted, taskAdmitted, candidateSwitched, handoffApplied, modelCalled, modelMeasured, driverOutput, runFinished:
				r, err := decodeVersionedTreeRecord(e, b.slots.interactionVersion)
				if err != nil || b.observe(e, r) != nil {
					return zero, errStorage
				}
			}
		}
	}
	if b.handoff != nil {
		b.page.HandoffState = b.handoff.deliveryState(b.page.State)
		if b.handoff.appliedSeq == 0 {
			// The admission contains the source selection, but its effort
			// belongs to the historical binding, never to today's root.
			source := b.handoff.record.Source
			read := func(seq int64) (session.TreeEvent, error) {
				rows, err := c.log.ReadPage(ctx, p.TreeID, start-1, seq, 1)
				if err != nil || len(rows) != 1 {
					return session.TreeEvent{}, errStorage
				}
				return rows[0], nil
			}
			e, err := read(source.Seq)
			if err != nil {
				return zero, err
			}
			origin, _, err := rootBindingAt(p.TreeID, e, read)
			if err != nil || origin.Selection != source.Selection {
				return zero, errStorage
			}
			b.page.Selection = usageSelection(origin.Selection, origin.Binding, true)
		}
	}
	if err := b.summarize(ctx); err != nil {
		return zero, err
	}
	return packTurnUsage(b.page)
}

type usageAttempt struct {
	row   localipc.TurnUsageRow
	calls []int64
}

// Only the call slots and samples are needed from the model usage replay.
// Repeated admissions replace the active slot but keep the old attempt.
type turnMeter struct {
	page      localipc.TurnUsagePage
	slots     treeState
	samples   modelSamples
	attempts  []*usageAttempt
	active    map[string]*usageAttempt
	handoff   *handoffAttempt
	followups map[int64]bool
}

func newTurnMeter(p localipc.TurnUsageParams, start int64) *turnMeter {
	b := &turnMeter{
		page:    localipc.TurnUsagePage{TreeID: p.TreeID, RunID: p.RunID, HeadSeq: p.HeadSeq, StartSeq: start, Offset: p.Offset, State: running},
		samples: make(modelSamples), active: make(map[string]*usageAttempt),
	}
	b.slots.view.TreeID = p.TreeID
	b.slots.calls = make(map[string]taskCall)
	return b
}

func usageSelection(s selectionRecord, binding sessionBinding, root bool) localipc.TurnUsageSelection {
	out := localipc.TurnUsageSelection{Driver: s.Driver, ProviderID: s.Provider, ModelRef: s.Model, Role: s.Role}
	if root {
		out.Effort = binding.rootEffort()
	} else if e := binding.childEffort(); e != nil {
		out.Effort = *e
	}
	return out
}

func (b *turnMeter) begin(row localipc.TurnUsageRow, selected selectionRecord, binding sessionBinding) {
	root := row.TaskID == b.page.TreeID
	s := usageSelection(selected, binding, root)
	if root {
		b.page.Selection = s
	}
	row.Scope, row.Selection = "primary", &s
	if s.Driver != driver.NativeID {
		row.Scope = "official"
	}
	a := &usageAttempt{row: row}
	b.active[row.TaskID] = a
	b.attempts = append(b.attempts, a)
	b.slots.calls[row.TaskID] = taskCall{seq: row.AdmissionSeq}
}

func (b *turnMeter) observe(event session.TreeEvent, record any) error {
	seq, root := event.Seq, b.page.TreeID
	if err := b.samples.observe(&b.slots, event, record); err != nil {
		return err
	}
	switch r := record.(type) {
	case startRecord:
		if r.RunID != b.page.RunID || seq != b.page.StartSeq {
			return errStorage
		}
		b.slots.workspaceID, b.slots.interactionVersion = r.WorkspaceID, r.InteractionVersion
		b.begin(localipc.TurnUsageRow{TaskID: root, AdmissionSeq: seq, StartSeq: seq}, r.Selection, r.Binding)
		if r.OutputModality == agentprofile.Image {
			b.slots.calls[root] = taskCall{seq: seq, generateImage: true}
		}
		if r.Handoff != nil {
			b.handoff = &handoffAttempt{record: *r.Handoff, target: driver.Selection(r.Selection)}
		}
		if r.Route != nil {
			b.active[root].calls = append(b.active[root].calls, seq)
		}
	case taskAdmissionRecord:
		parent := b.active[r.ParentID]
		if r.RunID != b.page.RunID || parent == nil || parent.row.AdmissionSeq != r.ParentSeq {
			return errStorage
		}
		b.begin(localipc.TurnUsageRow{TaskID: r.TaskID, ParentTaskID: r.ParentID, ParentAdmissionSeq: r.ParentSeq, AdmissionSeq: seq}, r.Selection, r.Binding)
	case outputRecord:
		if r.RunID != b.page.RunID {
			return errStorage
		}
		if r.Event.Type == "task_start" {
			a := b.active[r.Event.TaskID]
			if a == nil || r.AdmissionSeq == nil || *r.AdmissionSeq != a.row.AdmissionSeq || a.row.StartSeq != 0 {
				return errStorage
			}
			a.row.StartSeq = seq
		}
	case candidateSwitchRecord:
		previous := b.active[r.TaskID]
		if r.RunID != b.page.RunID || previous == nil || previous.row.AdmissionSeq != r.AdmissionSeq || previous.row.StartSeq == 0 {
			return errStorage
		}
		next := previous.row
		next.StartSeq = seq
		b.begin(next, r.Selection, r.Binding)
	case modelCallRecord:
		a := b.active[r.TaskID]
		if r.RunID != b.page.RunID || a == nil || a.row.AdmissionSeq != r.AdmissionSeq || a.row.StartSeq == 0 {
			return errStorage
		}
		a.calls = append(a.calls, seq)
		if r.Followup != nil {
			if b.followups == nil {
				b.followups = make(map[int64]bool)
			}
			b.followups[seq] = true
			break
		}
		b.slots.applyModelCall(seq, r)
	case handoffReceiptRecord:
		if b.handoff == nil || r.RunID != b.page.RunID || r.TaskID != root || r.StartSeq != b.page.StartSeq || r.BackendRef != b.handoff.target.BackendRef {
			return errStorage
		}
		b.handoff.appliedSeq = seq
	case finishRecord:
		if r.RunID != b.page.RunID {
			return errStorage
		}
		b.page.State = r.State
	}
	return nil
}

func packTurnUsage(page localipc.TurnUsagePage) (localipc.TurnUsageResult, error) {
	var zero localipc.TurnUsageResult
	if page.Offset < 0 || page.Offset >= int64(len(page.Rows)) {
		return zero, errInvalidHistoryCursor
	}
	envelope, err := historyFrame(localipc.Empty{})
	if err != nil {
		return zero, errStorage
	}
	rows := page.Rows[page.Offset:]
	page.Rows = []localipc.TurnUsageRow{}
	header, err := json.Marshal(localipc.TurnUsageResult{TurnUsage: page})
	if err != nil {
		return zero, errStorage
	}
	used := len(envelope) - len("{}") + len(header)
	for i, row := range rows[:min(len(rows), localipc.TurnUsageLimit)] {
		raw, err := json.Marshal(row)
		if err != nil {
			return zero, errStorage
		}
		used += len(raw)
		if i != 0 {
			used++
		}
		var next int64
		cursor := 0
		if i+1 < len(rows) {
			next = page.Offset + int64(i+1)
			cursor = len(`,"next_offset":""`) + len(strconv.FormatInt(next, 10))
		}
		if used+cursor > localipc.RootHistoryFrameBytes {
			break
		}
		page.Rows = append(page.Rows, row)
		page.NextOffset = next
	}
	result := localipc.TurnUsageResult{TurnUsage: page}
	if _, err := historyFrame(result); err != nil {
		return zero, errStorage
	}
	return result, nil
}

func compareUsageRows(a, b localipc.TurnUsageRow) int {
	return cmp.Or(cmp.Compare(a.AdmissionSeq, b.AdmissionSeq), cmp.Compare(a.StartSeq, b.StartSeq), cmp.Compare(a.FirstCallSeq, b.FirstCallSeq))
}

func (b *turnMeter) summarize(ctx context.Context) error {
	var total turnUsageTotals
	type groupKey struct {
		localipc.ModelUsageKey
		followup bool
	}
	for _, a := range b.attempts {
		groups := make(map[groupKey]*turnUsageGroup)
		hasMain := false
		for _, seq := range a.calls {
			if err := context.Cause(ctx); err != nil {
				return err
			}
			s := b.samples[seq]
			key := groupKey{s.key, b.followups[seq]}
			g := groups[key]
			if g == nil {
				row := a.row
				row.Call, row.FirstCallSeq = new(s.key), seq
				if key.followup {
					row.Scope, row.Selection = "auxiliary", nil
				}
				switch s.key.Purpose {
				case "compact", "handoff", "routing":
					row.Scope, row.Selection = "auxiliary", nil
				case "drawing":
					if !b.slots.calls[row.TaskID].generateImage {
						row.Scope, row.Selection = "auxiliary", nil
					}
				}
				hasMain = hasMain || row.Selection != nil
				g = &turnUsageGroup{row: row}
				groups[key] = g
			}
			summary := s.summary()
			unsplit := s.inclusive && s.usage.UnsplitPrompt()
			if !g.totals.add(summary, unsplit) || !total.add(summary, unsplit) {
				return errStorage
			}
		}
		if !hasMain {
			b.page.Rows = append(b.page.Rows, a.row)
		}
		for _, g := range groups {
			g.row.Summary = g.totals.summary()
			b.page.Rows = append(b.page.Rows, g.row)
		}
	}
	b.page.Summary = total.summary()
	slices.SortFunc(b.page.Rows, compareUsageRows)
	return nil
}

type turnUsageGroup struct {
	row    localipc.TurnUsageRow
	totals turnUsageTotals
}

type turnUsageTotals struct {
	counts localipc.TurnUsageSummary
	values localipc.ModelUsageSummary
}

func (t *turnUsageTotals) add(one localipc.ModelUsageSummary, unsplit bool) bool {
	sum, ok := sumModelRows(t.values, one)
	if !ok {
		return false
	}
	t.values = sum
	c := &t.counts
	if unsplit {
		c.UnsplitPromptCalls++
	}
	if one.UncachedInputTokens != nil {
		c.UncachedInputTokensCalls++
	}
	if one.CacheReadTokens != nil {
		c.CacheReadTokensCalls++
	}
	if one.CacheWriteTokens != nil {
		c.CacheWriteTokensCalls++
	}
	if one.OutputTokens != nil {
		c.OutputTokensCalls++
	}
	if one.ReasoningTokens != nil {
		c.ReasoningTokensCalls++
	}
	if one.TotalTokens != nil {
		c.TotalTokensCalls++
	}
	return true
}

func (t turnUsageTotals) summary() localipc.TurnUsageSummary {
	s, v := t.counts, t.values
	s.Calls, s.UsageReportedCalls, s.CacheSampleCalls = v.Calls, v.UsageReportedCalls, v.CacheSampleCalls
	s.CacheSampleReadTokens, s.CacheSampleDenominatorTokens = v.CacheSampleReadTokens, v.CacheSampleDenominatorTokens
	s.TotalTokens, s.ReasoningTokens, s.OutputTokens = v.TotalTokens, v.ReasoningTokens, v.OutputTokens
	s.UncachedInputTokens, s.CacheReadTokens, s.CacheWriteTokens = v.UncachedInputTokens, v.CacheReadTokens, v.CacheWriteTokens
	if v.ReportedCostCalls > 0 {
		s.CostsMicros, s.ReportedCostCalls = v.CostsMicros, v.ReportedCostCalls
	}
	s.EstimatedUSDMicros, s.EstimatedCostCalls = v.EstimatedUSDMicros, v.EstimatedCostCalls
	return s
}
