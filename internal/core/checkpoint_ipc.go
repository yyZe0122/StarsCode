package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

const (
	turnRewound              = "turn.rewound"
	errRewindConflict        = localipc.CommandError("rewind_conflict")
	errCheckpointUnavailable = localipc.CommandError("checkpoint_unavailable")
)

type rewindAuthorization struct {
	run, workspace, token, codeToken string
	head                             int64
}

func (s *treeState) rewindBoundary() error {
	if s.active != "" || len(s.view.Pending) > 0 || s.workflowBusy() || len(s.pendingSteers) > 0 {
		return errRunBusy
	}
	for _, a := range s.handoffs {
		if a.appliedSeq == 0 && a.reason == string(driver.HandoffUnconfirmed) {
			return localipc.CommandError(driver.HandoffUnconfirmed)
		}
	}
	return nil
}

func (s *treeState) checkRewind(change contextChange) error {
	if err := s.rewindBoundary(); err != nil {
		return err
	}
	starts := s.ruleStarts[change.RunID]
	if !localipc.ValidRewindScope(change.Scope) || change.TaskID != s.view.TreeID || change.Ref != "" || change.Input != nil ||
		len(starts) == 0 || starts[0].seq != change.AdmissionSeq || s.runEnds[change.RunID] == 0 || s.conversation.hidden[change.RunID] != 0 ||
		change.Scope != "conversation" && s.conversation.restored[change.RunID] {
		return errRewindConflict
	}
	return nil
}

// The conversation and code suffixes differ after a code-only rewind.
// Only an exact slot retired by committed history may be skipped on disk.
type checkpointRange struct {
	selected session.CheckpointKey
	visible  int
	code     []session.CheckpointKey
	retired  map[session.CheckpointKey]bool // true if the code was restored
}

func (s *treeState) checkpointTurns(run string) (checkpointRange, error) {
	var turns checkpointRange
	starts := s.ruleStarts[run]
	if len(starts) == 0 || s.conversation.hidden[run] != 0 || s.runEnds[run] == 0 {
		return turns, errNotFound
	}
	turns.retired = make(map[session.CheckpointKey]bool)
	for _, t := range slices.Backward(s.conversation.turns) {
		if t.meta.StartSeq < starts[0].seq {
			break
		}
		key := session.CheckpointKey{TreeID: s.view.TreeID, RunID: t.meta.RunID, StartSeq: t.meta.StartSeq}
		hidden, restored := s.conversation.hidden[key.RunID] != 0, s.conversation.restored[key.RunID]
		if !hidden {
			turns.selected = key
			turns.visible++
		}
		if hidden || restored {
			turns.retired[key] = restored
		} else {
			turns.code = append(turns.code, key)
		}
	}
	slices.Reverse(turns.code)
	if turns.selected.RunID != run {
		return turns, errNotFound
	}
	return turns, nil
}

func checkpointPageResult(d CheckpointDiff, offset int) *localipc.CheckpointPage {
	page := &localipc.CheckpointPage{Kind: d.Kind, Offset: offset, NextOffset: d.NextOffset, Preview: d.Preview, Entries: make([]localipc.CheckpointEntry, len(d.Entries))}
	for i, e := range d.Entries {
		page.Entries[i] = localipc.CheckpointEntry{Path: e.Path, Status: e.Status, EntryID: e.EntryID, Additions: e.Additions, Deletions: e.Deletions, Binary: e.Binary, TooLarge: e.TooLarge}
	}
	return page
}

func (c *Core) CheckpointCommand(ctx context.Context, method string, p localipc.CheckpointParams) (localipc.CheckpointResult, error) {
	result := localipc.CheckpointResult{}
	r := &result.Checkpoint
	r.Method, r.TreeID, r.RunID, r.HeadSeq = method, p.TreeID, p.RunID, p.HeadSeq
	if err := ctx.Err(); err != nil {
		return localipc.CheckpointResult{}, err
	}
	q := CheckpointDiffQuery{Offset: p.Offset, EntryID: p.EntryID}
	switch method {
	case localipc.WorkflowGatePreview, localipc.WorkflowGateAnswer:
		gate := WorkflowGateParams{Workspace: p.Workspace, TreeID: p.TreeID, RunID: p.RunID, GateID: p.GateID, ApprovalID: p.ApprovalID}
		r.GateID, r.ApprovalID = gate.GateID, gate.ApprovalID
		if method == localipc.WorkflowGateAnswer {
			return result, c.answerWorkflowGate(localipc.WithCheckpointReceipt(c.life, ctx, *r), WorkflowGateAnswerParams{WorkflowGateParams: gate, Decision: p.Decision, Feedback: p.Feedback})
		}
		if p.Input == nil {
			return localipc.CheckpointResult{}, errNotFound
		}
		v, err := c.ReadWorkflowGatePreview(ctx, WorkflowGatePreviewParams{WorkflowGateParams: gate, Input: *p.Input, Diff: q})
		if err != nil {
			return localipc.CheckpointResult{}, err
		}
		r.Input, r.Diff = p.Input, checkpointPageResult(v.Diff, q.Offset)
		if q == (CheckpointDiffQuery{}) {
			r.Text = v.Text
		}
		return result, nil
	case localipc.TurnDiff, localipc.RewindPreview, localipc.RewindApply:
	default:
		return localipc.CheckpointResult{}, errNotFound
	}
	err := c.withSessionTree(p.Workspace, p.TreeID, false, func(t *turnTree, w sessionWorkspace) error {
		if err := c.checkIdleRoot(t, w, p.HeadSeq, method == localipc.TurnDiff); err != nil {
			return err
		}
		if !c.server.BindHistoryTree(ctx, t.id) {
			return errNotFound
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		s := t.state
		turns, err := s.checkpointTurns(p.RunID)
		if err != nil {
			return err
		}
		if method == localipc.TurnDiff {
			d, err := c.ComputeTurnDiff(ctx, s.workspace, turns.selected, q)
			if err != nil {
				return errCheckpointUnavailable
			}
			r.Diff = checkpointPageResult(d, q.Offset)
			return nil
		}
		if err := s.rewindBoundary(); err != nil {
			return err
		}
		if method == localipc.RewindPreview {
			return c.previewRewind(ctx, t, p, turns, r)
		}
		return c.applyRewind(ctx, t, p, turns, r)
	})
	if err != nil {
		return localipc.CheckpointResult{}, err
	}
	return result, nil
}

func (c *Core) previewRewind(ctx context.Context, t *turnTree, p localipc.CheckpointParams, turns checkpointRange, r *localipc.CheckpointReply) error {
	t.rewind = nil
	var nonce [32]byte
	rand.Read(nonce[:])
	r.Token, r.TurnCount = hex.EncodeToString(nonce[:]), turns.visible
	preview, err := c.planRewind(ctx, t.state.workspace, turns)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	r.NativeOnly = preview.NativeOnly
	paths := preview.Paths
	switch {
	case errors.Is(err, ErrRewindConflict):
		r.Status, paths = "conflict", preview.Conflicts
	case err != nil:
		r.Status, paths = "unavailable", nil
		preview.Token = ""
	default:
		r.Status = "ready"
	}
	r.PathCount = len(paths)
	total := 0
	for _, path := range paths {
		total += len(path)
		if total > localipc.MaxDiffPathBytes || len(r.Paths) == localipc.MaxDiffEntries {
			break
		}
		r.Paths = append(r.Paths, path)
	}
	t.rewind = &rewindAuthorization{run: p.RunID, workspace: p.Workspace, head: p.HeadSeq, token: r.Token, codeToken: preview.Token}
	return nil
}

func (c *Core) applyRewind(ctx context.Context, t *turnTree, p localipc.CheckpointParams, turns checkpointRange, r *localipc.CheckpointReply) error {
	grant := t.rewind
	if grant == nil || grant.run != p.RunID || grant.workspace != p.Workspace || grant.head != p.HeadSeq || grant.token != p.Token || !localipc.ValidRewindScope(p.Scope) {
		return errRewindConflict
	}
	t.rewind = nil
	change := contextChange{RunID: p.RunID, TaskID: t.id, AdmissionSeq: turns.selected.StartSeq, Op: turnRewound, Scope: p.Scope}
	// Check the complete conversation transition and public frame before any
	// publication. ApplyCodeRewind rechecks all images and stages all files.
	view, _, err := t.state.projectRow(p.HeadSeq+1, change, c.history, true)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(change)
	if err != nil {
		return errStorage
	}
	if _, _, err := checkedTreePayload(view, contextChanged, change, raw); err != nil {
		return errStorage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.life.Err() != nil {
		return errClosing
	}
	r.Scope = p.Scope
	if p.Scope != "conversation" {
		if grant.codeToken == "" {
			return errRewindConflict
		}
		applied, err := c.applyCodeRewind(ctx, t.state.workspace, turns, grant.codeToken)
		r.Applied = len(applied)
		if err != nil {
			if r.Applied == 0 {
				return errRewindConflict
			}
			r.Status = "code_partial"
			return nil
		}
	}
	// Once a code publication succeeded, do not let a disconnect discard
	// the corresponding audit append. Never retry an ambiguous append.
	committed := *r
	committed.Status = "applied"
	preserved, err := c.commitTreeRecord(localipc.WithCheckpointReceipt(c.cutoff, ctx, committed), t, contextChanged, change, func(event session.TreeEvent) (session.TreeEvent, error) {
		return c.confirmTreeEvent(c.cutoff, t, event)
	})
	if err != nil {
		if p.Scope == "conversation" {
			return err
		}
		r.Status = "code_applied_only"
		if preserved {
			r.Status = "code_applied_log_unknown"
		}
		return nil
	}
	r.Status = "applied"
	return nil
}
