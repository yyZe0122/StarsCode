package core

import (
	"context"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

// TaskHistory projects a node's invocations and direct child links at a fixed
// committed head. Filtering by admission never changes the physical window.
func (c *Core) TaskHistory(ctx context.Context, p localipc.TaskHistoryParams) (localipc.TaskHistoryResult, error) {
	if !c.beginActivity() {
		return localipc.TaskHistoryResult{}, errClosing
	}
	defer c.endActivity()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(c.life, func() { cancel(errClosing) })
	defer stop()

	result, err := c.readTaskHistory(ctx, p)
	if c.life.Err() != nil {
		return localipc.TaskHistoryResult{}, errClosing
	}
	if cause := context.Cause(ctx); cause != nil {
		return localipc.TaskHistoryResult{}, cause
	}
	if errors.Is(err, errStorage) {
		return localipc.TaskHistoryResult{}, errStorage
	}
	return result, err
}

type taskHistoryQuery struct {
	localipc.TaskHistoryParams
	tree *turnTree
	log  treeLog
	// Older v2 Native output only carries the admission on task_start.
	admissions map[int64]int64
}

func (c *Core) readTaskHistory(ctx context.Context, p localipc.TaskHistoryParams) (localipc.TaskHistoryResult, error) {
	var zero localipc.TaskHistoryResult
	w, err := c.historyWorkspace(p.Workspace)
	if err != nil {
		return zero, errInvalidWorkspace
	}
	if !idPattern.MatchString(p.TreeID) {
		return zero, errNotFound
	}
	q := taskHistoryQuery{TaskHistoryParams: p, tree: c.tree(p.TreeID), log: c.log}
	defer c.releaseTree(q.tree)
	known, err := c.historyNode(ctx, &q, w.matches)
	if err != nil {
		return zero, err
	}
	if !known {
		if err := q.checkAdmission(ctx); err != nil {
			return zero, err
		}
	}
	low, high, err := historyRange(1, p.HeadSeq, p.HeadSeq, p.BeforeSeq, p.AfterSeq)
	if err != nil {
		return zero, err
	}
	rows, err := c.historyRows(ctx, p.TreeID, p.HeadSeq, low, high, p.AfterSeq == nil)
	if err != nil {
		return zero, errStorage
	}
	page, err := packHistory(ctx, rows, low, high, p.AfterSeq == nil,
		func(row session.TreeEvent) (localipc.TaskHistoryRecord, bool, error) {
			return c.projectTaskHistory(ctx, &q, row)
		}, func(span historySpan, records []localipc.TaskHistoryRecord) localipc.TaskHistoryResult {
			return localipc.TaskHistoryResult{TaskHistory: localipc.TaskHistoryPage{
				TreeID: p.TreeID, TaskID: p.TaskID, HeadSeq: p.HeadSeq, AdmissionSeq: p.AdmissionSeq,
				Records: records, NextBeforeSeq: span.first, NextAfterSeq: span.last, HasMore: span.more,
			}}
		})
	if check := q.tree.checkHistoryRead(ctx); check != nil {
		return zero, check
	}
	if err != nil {
		return zero, errStorage
	}
	return page, nil
}

// The permanent node set covers the latest committed head. A start at or
// before an older head also proves membership, even after several resumes.
func (c *Core) historyNode(ctx context.Context, q *taskHistoryQuery, match func(string, string) bool) (bool, error) {
	t := q.tree
	if !t.mu.lockUntil(ctx) {
		return false, context.Cause(ctx)
	}
	defer t.mu.Unlock()
	state, err := c.historyState(ctx, t, q.HeadSeq, match)
	if err != nil {
		return false, err
	}
	if q.HeadSeq < 1 || q.HeadSeq > state.view.Seq {
		return false, errInvalidHistoryCursor
	}
	if _, ok := state.nodes[q.TaskID]; !ok || !idPattern.MatchString(q.TaskID) {
		return false, errNotFound
	}
	if q.AdmissionSeq != nil {
		return false, nil // Verify the exact physical admission independently.
	}
	if q.TaskID == q.TreeID || q.HeadSeq == state.view.Seq {
		return true, nil
	}
	for _, starts := range state.ruleStarts {
		for _, start := range starts {
			if start.seq > q.HeadSeq {
				break
			}
			if start.taskID == q.TaskID {
				return true, nil
			}
		}
	}
	return false, nil
}

// An admission can be committed without a subsequent start. In that case an
// older head needs evidence from the log itself. A supplied sequence always
// addresses just one row. Neither path opens any private input.
func (q *taskHistoryQuery) checkAdmission(ctx context.Context) error {
	first, end := int64(1), q.HeadSeq
	if q.AdmissionSeq != nil {
		first, end = *q.AdmissionSeq, *q.AdmissionSeq
		if first < 1 || first > q.HeadSeq {
			return errNotFound
		}
	}
	for first <= end {
		rows, err := q.log.ReadPage(ctx, q.TreeID, q.HeadSeq, first, int(min(end-first+1, localipc.RootHistoryPageEvents)))
		if err != nil || len(rows) == 0 {
			return errStorage
		}
		for _, row := range rows {
			if row.Type != taskAdmitted {
				if q.AdmissionSeq == nil {
					continue
				}
				if row.Type != runStarted && row.Type != driverOutput {
					return errNotFound
				}
			}
			record, err := q.decode(ctx, row)
			if err != nil {
				return errStorage
			}
			switch r := record.(type) {
			case startRecord:
				if q.TaskID == q.TreeID {
					return nil
				}
			case taskAdmissionRecord:
				if r.TaskID == q.TaskID {
					return nil
				}
			}
		}
		first += int64(len(rows))
	}
	return errNotFound
}

// Root output has no admission field. For older Native leaves, locate the
// last committed start of this node in this run at the event's own sequence.
func (q *taskHistoryQuery) start(ctx context.Context, run, task string, seq int64) (int64, error) {
	if !q.tree.mu.lockUntil(ctx) {
		return 0, context.Cause(ctx)
	}
	defer q.tree.mu.Unlock()
	if !q.tree.seeded {
		return 0, errNotFound
	}
	starts := q.tree.state.ruleStarts[run]
	if task == q.TreeID && len(starts) != 0 {
		return starts[0].seq, nil
	}
	for _, start := range slices.Backward(starts[:nextRuleStart(starts, seq)]) {
		if start.taskID == task {
			return start.seq, nil
		}
	}
	return 0, nil
}

func (q *taskHistoryQuery) decode(ctx context.Context, row session.TreeEvent) (any, error) {
	record, err := decodeTreeRecord(row)
	r, ok := record.(outputRecord)
	if err != nil || !ok || r.AdmissionSeq != nil || r.Event.Type != "task_start" {
		return record, err
	}
	// Before explicit child admissions, a Native task_start itself established
	// the leaf. Only use a start recognized by v2 replay, never an arbitrary ID.
	id := r.Event.TaskID
	if id == q.TreeID || !idPattern.MatchString(id) {
		return nil, nil
	}
	start, err := q.start(ctx, r.RunID, id, row.Seq)
	if err != nil || start != row.Seq {
		return nil, err
	}
	parent, err := q.start(ctx, r.RunID, q.TreeID, row.Seq)
	return taskAdmissionRecord{RunID: r.RunID, TaskID: id, ParentID: q.TreeID, ParentSeq: parent}, err
}

func (q *taskHistoryQuery) outputAdmission(ctx context.Context, row outputRecord, seq int64) (int64, error) {
	if row.AdmissionSeq != nil {
		return *row.AdmissionSeq, nil
	}
	start, err := q.start(ctx, row.RunID, q.TaskID, seq)
	if err != nil || start == 0 || q.TaskID == q.TreeID {
		return start, err
	}
	if admission, ok := q.admissions[start]; ok {
		return admission, nil
	}
	rows, err := q.log.ReadPage(ctx, q.TreeID, q.HeadSeq, start, 1)
	if err != nil || len(rows) != 1 {
		return 0, errStorage
	}
	record, err := decodeTreeRecord(rows[0])
	if sw, ok := record.(candidateSwitchRecord); ok && err == nil && sw.TaskID == q.TaskID && sw.RunID == row.RunID {
		return sw.AdmissionSeq, nil
	}
	r, ok := record.(outputRecord)
	if err != nil || !ok || r.Event.Type != "task_start" || r.Event.TaskID != q.TaskID || r.RunID != row.RunID {
		return 0, errStorage
	}
	admission := start
	if r.AdmissionSeq != nil {
		admission = *r.AdmissionSeq
	}
	if q.admissions == nil {
		q.admissions = make(map[int64]int64)
	}
	q.admissions[start] = admission
	return admission, nil
}

func (c *Core) projectTaskHistory(ctx context.Context, q *taskHistoryQuery, row session.TreeEvent) (localipc.TaskHistoryRecord, bool, error) {
	var r localipc.TaskHistoryRecord
	switch row.Type {
	case runStarted, runFinished, taskAdmitted, candidateSwitched, taskState, taskCancel, driverOutput, steerState:
	default:
		return r, false, nil
	}
	record, err := q.decode(ctx, row)
	if err != nil {
		return r, false, err
	}
	r.Seq, r.At, r.Type = row.Seq, row.At, row.Type
	switch v := record.(type) {
	case startRecord:
		if q.TaskID != q.TreeID {
			return r, false, nil
		}
		r.RunID, r.AdmissionSeq = v.RunID, row.Seq
		r.Steered = q.Steering && v.SteeredFrom != nil
	case steerStateRecord:
		if !q.Steering || v.State != steerApplied || q.TaskID != q.TreeID {
			return r, false, nil
		}
		e, err := q.tree.appliedSteer(ctx, v, row.Seq)
		if err != nil || q.AdmissionSeq != nil && e.StartSeq != *q.AdmissionSeq {
			return r, false, err
		}
		r.Type, r.RunID, r.SteerID, r.AdmissionSeq = localipc.SteerApplied, v.RunID, v.SteerID, e.StartSeq
		r.Input, err = c.projectInput(ctx, e.Input)
		return r, true, err
	case finishRecord:
		if q.TaskID != q.TreeID {
			return r, false, nil
		}
		r.Failure = v.Failure
		r.RunID, r.State = v.RunID, v.State
		r.AdmissionSeq, err = q.start(ctx, v.RunID, q.TreeID, row.Seq)
	case taskAdmissionRecord:
		r.RunID = v.RunID
		switch q.TaskID {
		case v.TaskID:
			r.Type, r.AdmissionSeq = taskAdmitted, row.Seq
		case v.ParentID:
			r.Type, r.AdmissionSeq = "child.admitted", v.ParentSeq
			r.Child = &localipc.LineageEntry{TaskID: v.TaskID, AdmissionSeq: row.Seq}
		default:
			return r, false, nil
		}
	case candidateSwitchRecord:
		if !q.ProfileModelCandidates || v.TaskID != q.TaskID {
			return r, false, nil
		}
		r.RunID, r.AdmissionSeq = v.RunID, v.AdmissionSeq
	case taskStateRecord:
		if v.TaskID != q.TaskID {
			return r, false, nil
		}
		r.Failure = v.Failure
		r.RunID, r.AdmissionSeq, r.State, r.Reason = v.RunID, v.Seq, v.State, v.Reason
	case taskCancelRecord:
		if v.TaskID != q.TaskID {
			return r, false, nil
		}
		r.RunID, r.AdmissionSeq, r.Reason = v.RunID, v.Seq, string(v.Reason)
	case outputRecord:
		e := v.Event
		if e.TaskID != q.TaskID && !(e.TaskID == "" && q.TaskID == q.TreeID) {
			return r, false, nil
		}
		r.RunID, r.Type = v.RunID, e.Type
		if q.ToolCalls {
			r.ToolCallSeq = e.ToolCallSeq
		}
		switch e.Type {
		case "task_start", "task_end":
			if q.TaskID == q.TreeID {
				return r, false, nil
			}
			if e.Type == "task_end" {
				r.Failure = v.Failure
				r.State = taskEndState(e)
				if q.IncludePlanetFailure && q.AllowWorkflows {
					r.PlanetFailure = v.PlanetFailure
				}
			}
		default:
			var visible bool
			r.Text, r.Tool, visible = c.historyDisplay(e, true, q.ModelFallbackNotice)
			if !visible {
				return r, false, nil
			}
		}
		r.AdmissionSeq, err = q.outputAdmission(ctx, v, row.Seq)
	default:
		return r, false, nil
	}
	if err != nil || r.AdmissionSeq == 0 || q.AdmissionSeq != nil && *q.AdmissionSeq != r.AdmissionSeq {
		return r, false, err
	}
	if r.Type == runStarted || r.Type == taskAdmitted {
		r.Input, err = c.projectHistoryInput(ctx, q.TreeID, row.Seq, record)
	}
	if q.ProfileModelCandidates && r.Child == nil {
		r.Candidate = candidateNotice(q.TreeID, row.Seq, record)
	}
	return r, true, err
}
