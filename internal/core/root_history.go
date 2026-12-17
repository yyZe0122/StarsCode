package core

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const errInvalidHistoryCursor = localipc.CommandError("invalid_cursor")

var longestHistoryRequestID = strings.Repeat("q", 64)

// RootHistory projects a page of committed v2 root output at the caller's head.
func (c *Core) RootHistory(ctx context.Context, p localipc.RootHistoryParams) (localipc.RootHistoryResult, error) {
	if !c.beginActivity() {
		return localipc.RootHistoryResult{}, errClosing
	}
	defer c.endActivity()

	enhanced := p.IncludeInput || p.IncludeMedia || p.ProfileModelCandidates || p.Steering
	_, info, workspaceID, err := resolveWorkspace(p.Workspace)
	if err != nil {
		if enhanced {
			return localipc.RootHistoryResult{}, errInvalidWorkspace
		}
		return localipc.RootHistoryResult{}, commandError(errInvalidWorkspace, err)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	result, err := c.readRootHistory(ctx, p, func(path, id string) bool {
		return workspaceID == id && workspaceMatches(path, info, id)
	})
	if c.life.Err() != nil {
		return localipc.RootHistoryResult{}, errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return localipc.RootHistoryResult{}, cause
	}
	if enhanced && errors.Is(err, errStorage) {
		return localipc.RootHistoryResult{}, errStorage
	}
	return result, err
}

func (c *Core) readRootHistory(ctx context.Context, p localipc.RootHistoryParams, matchWorkspace func(string, string) bool) (localipc.RootHistoryResult, error) {
	t := c.tree(p.TreeID)
	defer c.releaseTree(t)
	low, high, err := c.rootHistoryBounds(ctx, t, p, matchWorkspace)
	if err != nil {
		return localipc.RootHistoryResult{}, err
	}
	rows, err := c.historyRows(ctx, p.TreeID, p.HeadSeq, low, high, p.AfterSeq == nil)
	if err != nil {
		return localipc.RootHistoryResult{}, commandError(errStorage, err)
	}
	result, err := packHistory(ctx, rows, low, high, p.AfterSeq == nil,
		func(row session.TreeEvent) (localipc.RootHistoryRecord, bool, error) {
			return c.projectRootHistory(ctx, p, row)
		}, func(span historySpan, records []localipc.RootHistoryRecord) localipc.RootHistoryResult {
			return localipc.RootHistoryResult{RootHistory: localipc.RootHistoryPage{
				TreeID: p.TreeID, HeadSeq: p.HeadSeq, RunID: p.RunID, Records: records,
				NextBeforeSeq: span.first, NextAfterSeq: span.last, HasMore: span.more,
			}}
		})
	if check := t.checkHistoryRead(ctx); check != nil {
		return localipc.RootHistoryResult{}, check
	}
	if err != nil {
		return localipc.RootHistoryResult{}, commandError(errStorage, err)
	}
	return result, nil
}

// Readers keep their reference but release the tree lock during page and
// input I/O. An append preserves the fixed prefix. A move invalidates it.
func (t *turnTree) checkHistoryRead(ctx context.Context) error {
	if !t.mu.lockUntil(ctx) {
		return context.Cause(ctx)
	}
	defer t.mu.Unlock()
	if !t.seeded {
		return errNotFound
	}
	return nil
}

func (c *Core) historyRows(ctx context.Context, treeID string, head, low, high int64, backward bool) ([]session.TreeEvent, error) {
	first, count := int64(1), 0
	if low <= high {
		count = int(min(high-low+1, localipc.RootHistoryPageEvents))
		first = low
		if backward {
			first = high - int64(count) + 1
		}
	}
	return c.log.ReadPage(ctx, treeID, head, first, count)
}

// Resolve the permitted range under the Core tree lock. Page I/O and framing
// only need these sequence numbers, so they can run alongside live appends.
func (c *Core) rootHistoryBounds(ctx context.Context, t *turnTree, p localipc.RootHistoryParams, matchWorkspace func(string, string) bool) (int64, int64, error) {
	if !idPattern.MatchString(p.TreeID) {
		return 0, 0, errNotFound
	}
	if !t.mu.lockUntil(ctx) {
		return 0, 0, context.Cause(ctx)
	}
	defer t.mu.Unlock()
	state, err := c.historyState(ctx, t, p.HeadSeq, matchWorkspace)
	if err != nil {
		return 0, 0, err
	}

	low, high := int64(1), p.HeadSeq
	if p.RunID != "" {
		starts := state.ruleStarts[p.RunID]
		if len(starts) == 0 {
			return 0, 0, errNotFound
		}
		low = starts[0].seq
		if end := state.runEnds[p.RunID]; end != 0 {
			high = min(high, end)
		}
	}
	if p.HeadSeq < 1 || p.HeadSeq > state.view.Seq {
		return 0, 0, errInvalidHistoryCursor
	}
	if low > p.HeadSeq {
		return 0, 0, errNotFound
	}
	return historyRange(low, high, p.HeadSeq, p.BeforeSeq, p.AfterSeq)
}

// The caller holds t.mu. Verify the stored workspace before inspecting any
// requested run, task, admission or cursor, including on a cold tree.
func (c *Core) historyState(ctx context.Context, t *turnTree, head int64, matchWorkspace func(string, string) bool) (*treeState, error) {
	if err := context.Cause(ctx); err != nil {
		return nil, err
	}
	state := t.state
	if state != nil && state.view.Seq != 0 {
		// Every committed start after the first has the same workspace.
		if !matchWorkspace(state.workspace, state.workspaceID) {
			return nil, errNotFound
		}
	} else if err := c.matchFirstHistoryEvent(ctx, t.id, matchWorkspace); err != nil {
		return nil, err
	}
	if t.problem != nil {
		return nil, t.problem
	}
	if state == nil || state.view.Seq == 0 || t.lease.Load() == nil && head > state.view.Seq {
		var err error
		state, err = c.syncTree(ctx, t, nil)
		if errors.Is(err, errUnsupportedTree) {
			return nil, errNotFound
		}
		if err != nil {
			return nil, err
		}
	}

	if state.lastRun == "" {
		return nil, errNotFound
	}
	if state.active != "" {
		lease := t.lease.Load()
		if state.instance != c.instance || lease == nil || lease.id != state.active {
			return nil, errRunUnresolved
		}
	}
	if state.selection.Driver == "" {
		return nil, errUnsupportedTree
	}
	if !c.server.BindHistoryTree(ctx, t.id) {
		return nil, errNotFound
	}
	return state, nil
}

func historyRange(low, high, head int64, before, after *int64) (int64, int64, error) {
	switch {
	case before != nil && after != nil:
		return 0, 0, errInvalidHistoryCursor
	case before != nil:
		if *before < 0 || *before > head {
			return 0, 0, errInvalidHistoryCursor
		}
		high = min(high, *before-1)
	case after != nil:
		if *after < 0 || *after > head {
			return 0, 0, errInvalidHistoryCursor
		}
		if *after >= high {
			high = 0
		} else {
			low = max(low, *after+1)
		}
	}
	return low, high, nil
}

func (c *Core) matchFirstHistoryEvent(ctx context.Context, treeID string, matchWorkspace func(string, string) bool) error {
	first, err := c.log.FirstEvent(ctx, treeID)
	if errors.Is(err, fs.ErrNotExist) {
		return errNotFound
	}
	if err != nil {
		return commandError(errStorage, err)
	}
	if first.Type != runStarted {
		return errNotFound
	}
	start, err := decodeFirstRoot(first, c.history)
	if err != nil {
		return commandError(errStorage, err)
	}
	if !matchWorkspace(start.Workspace, start.WorkspaceID) {
		return errNotFound
	}
	return nil
}

type historySpan struct {
	first, last int64
	more        bool
}

// Both projections cover physical rows, including rows hidden by a filter.
func packHistory[R, V any](ctx context.Context, rows []session.TreeEvent, low, high int64, backward bool,
	project func(session.TreeEvent) (R, bool, error), result func(historySpan, []R) V) (V, error) {
	var zero V
	var span historySpan
	records := make([]R, 0, len(rows))
	var recordsBytes int
	for i := range rows {
		if err := context.Cause(ctx); err != nil {
			return zero, err
		}
		row := rows[i]
		if backward {
			row = rows[len(rows)-1-i]
		}
		record, visible, err := project(row)
		if err != nil {
			return zero, err
		}
		var addedBytes int
		if visible {
			raw, err := json.Marshal(record)
			if err != nil {
				return zero, err
			}
			addedBytes = len(raw)
			if len(records) != 0 {
				addedBytes++ // Separator between array elements.
			}
		}

		candidate := span
		if i == 0 {
			candidate.first, candidate.last = row.Seq, row.Seq
		}
		if backward {
			candidate.first, candidate.more = row.Seq, row.Seq > low
		} else {
			candidate.last, candidate.more = row.Seq, row.Seq < high
		}
		// The encoded envelope already contains the empty records array, its
		// actual cursors, and the longest possible request ID. Use the JSON
		// bytes of each record and separator to fill that array.
		frame, err := historyFrame(result(candidate, nil))
		if err != nil {
			return zero, err
		}
		if len(frame)+recordsBytes+addedBytes > localipc.RootHistoryFrameBytes {
			if i == 0 {
				return zero, localipc.ErrFrameSize
			}
			break
		}
		span = candidate
		if visible {
			records = append(records, record)
			recordsBytes += addedBytes
		}
	}
	if backward {
		slices.Reverse(records)
	}
	page := result(span, records)
	if _, err := historyFrame(page); err != nil {
		return zero, err
	}
	return page, nil
}

func historyFrame(result any) ([]byte, error) {
	return localipc.EncodeFrame(localipc.Result{RequestID: longestHistoryRequestID, Value: result})
}

func (c *Core) projectRootHistory(ctx context.Context, p localipc.RootHistoryParams, row session.TreeEvent) (localipc.RootHistoryRecord, bool, error) {
	var display localipc.RootHistoryRecord
	switch row.Type {
	case runStarted, runFinished, driverOutput, candidateSwitched, steerState:
	default:
		return display, false, nil
	}
	record, err := decodeTreeRecord(row)
	if err != nil {
		return display, false, err
	}
	display.Seq, display.At = row.Seq, row.At
	switch value := record.(type) {
	case steerStateRecord:
		if !p.Steering || value.State != steerApplied {
			return display, false, nil
		}
		display.Type, display.RunID, display.SteerID = localipc.SteerApplied, value.RunID, value.SteerID
		if p.IncludeInput {
			t := c.tree(p.TreeID)
			defer c.releaseTree(t)
			e, err := t.appliedSteer(ctx, value, row.Seq)
			if err != nil {
				return display, false, err
			}
			display.Input, err = c.projectInput(ctx, e.Input)
			if err != nil {
				return display, false, err
			}
		}
	case startRecord:
		display.Steered = p.Steering && value.SteeredFrom != nil
		display.Type, display.RunID = row.Type, value.RunID
		if p.IncludeInput {
			display.Input, err = c.projectHistoryInput(ctx, p.TreeID, row.Seq, value)
			if err != nil {
				return display, false, err
			}
		}
	case candidateSwitchRecord:
		if !p.ProfileModelCandidates || value.TaskID != p.TreeID {
			return display, false, nil
		}
		display.Type, display.RunID = row.Type, value.RunID
	case finishRecord:
		display.Failure = value.Failure
		display.Type, display.RunID, display.State = row.Type, value.RunID, value.State
		if value.State == failed && value.Error == string(driver.OfficialPermissionUnavailable) {
			display.Reason = value.Error
		}
		if p.IncludeMedia && value.State == completed {
			display.Media = value.Media
		}
	case outputRecord:
		e := value.Event
		if e.TaskID != "" && e.TaskID != p.TreeID {
			return display, false, nil
		}
		display.Type, display.RunID = e.Type, value.RunID
		var visible bool
		display.Text, display.Tool, visible = c.historyDisplay(e, p.IncludeInput || p.IncludeMedia, p.ModelFallbackNotice)
		return display, visible, nil
	}
	if p.ProfileModelCandidates {
		display.Candidate = candidateNotice(p.TreeID, row.Seq, record)
	}
	return display, true, nil
}

func (c *Core) historyDisplay(e driver.Event, enhanced, fallbackNotice bool) (text, tool string, visible bool) {
	switch e.Type {
	case driver.ModelFallback:
		return e.Text, "", fallbackNotice && e.IsModelFallback()
	case "delta", "thinking", "assistant_end":
		return e.Text, "", true
	case "tool_start", "tool_progress", "tool_end":
		if e.Tool == "ask_user" || enhanced && c.withholdTaskArguments(e) {
			return "", e.Tool, true
		}
		return e.Text, e.Tool, true
	}
	return "", "", false
}
